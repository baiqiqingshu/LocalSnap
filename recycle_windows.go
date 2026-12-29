package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	recycleCreate  = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	recycleParse   = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")
	recycleClass   = windows.GUID{0x3ad05575, 0x8857, 0x4850, [8]byte{0x92, 0x77, 0x11, 0xb8, 0x5b, 0xdb, 0x8e, 0x09}}
	recycleOpIID   = windows.GUID{0x947aab5f, 0x0a5c, 0x4c13, [8]byte{0xb4, 0xd6, 0x4b, 0xf7, 0x83, 0x6f, 0xc9, 0xf8}}
	recycleItemIID = windows.GUID{0x43826d1e, 0xe718, 0x42ee, [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	recycleSinkIID = windows.GUID{0x04b0f1a7, 0x9490, 0x44bc, [8]byte{0x96, 0xe1, 0x42, 0x96, 0xa3, 0x12, 0x52, 0xe2}}
	recycleUnknown = windows.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
)

func (a *App) Recycle(ids []string) error {
	if len(ids) == 0 {
		return errors.New("未选择图片")
	}
	return a.withRecycleSession(func() error { return a.recycleImages(ids) })
}

func (a *App) withRecycleSession(run func() error) error {
	v := windows.RtlGetVersion()
	if v.MajorVersion < 6 || (v.MajorVersion == 6 && v.MinorVersion < 2) {
		return errors.New("此系统不支持仅移入回收站")
	}
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE 也需要配对 CoUninitialize。
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		return fmt.Errorf("初始化回收站失败：%w", err)
	}
	defer windows.CoUninitialize()
	return run()
}

func (a *App) recycleImages(ids []string) error {
	seen := make(map[string]bool)
	var failures []error
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		path := a.mediaPath(id)
		if path == "" {
			failures = append(failures, fmt.Errorf("图片 %q 不在当前扫描中", id))
			continue
		}
		if err := recycleItem(path, "图片", func() error { return verifyRecycleImage(path, id) }); err != nil {
			failures = append(failures, fmt.Errorf("%s：%w", path, err))
			continue
		}
		a.mediaMu.Lock()
		delete(a.media, id)
		a.mediaMu.Unlock()
	}
	if len(failures) > 0 {
		return fmt.Errorf("已确认回收 %d/%d 张，其余失败或未确认：\n%w",
			len(seen)-len(failures), len(seen), errors.Join(failures...))
	}
	return nil
}

func (a *App) RecycleFolder(path string) error {
	return a.withRecycleSession(func() error {
		scanned := a.scanDirs[path]
		if scanned == nil || path == a.scanRoot || !strings.HasPrefix(path, strings.TrimSuffix(a.scanRoot, `\`)+`\`) ||
			!filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || filepath.Clean(path) != path ||
			!validMoveName(filepath.Base(path)) {
			return errors.New("只能回收当前图库中已扫描的子目录")
		}
		dirs := moveDirs{}
		defer dirs.close()
		if err := dirs.pin(a, filepath.Dir(path)); err != nil {
			return err
		}
		// 源目录本身不能持有禁止删除的句柄，交给 Shell 前再次核对其身份。
		verify := func() error {
			if err := verifyRecycleDrive(path); err != nil {
				return err
			}
			info, err := moveInfo(path)
			if err != nil {
				return err
			}
			if !info.IsDir() || !os.SameFile(info, scanned) {
				return errors.New("源目录已变化，请重新扫描")
			}
			return nil
		}
		if err := recycleItem(path, "文件夹", verify); err != nil {
			return err
		}
		a.mediaMu.Lock()
		defer a.mediaMu.Unlock()
		prefix := path + `\`
		for id, image := range a.media {
			if strings.HasPrefix(image, prefix) {
				delete(a.media, id)
			}
		}
		return nil
	})
}

func verifyRecycleDrive(path string) error {
	root, err := windows.UTF16PtrFromString(path[:3])
	if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return errors.New("无法确认该磁盘支持回收站")
	}
	return nil
}

func verifyRecycleImage(path, id string) error {
	if !filepath.IsAbs(path) || !isImage(path) || len(filepath.VolumeName(path)) != 2 ||
		filepath.Clean(path) != path || strings.Contains(path[2:], ":") {
		return errors.New("只支持本地磁盘上的图片绝对路径")
	}
	if err := verifyRecycleDrive(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || !info.Mode().IsRegular() || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("不是普通文件或为重解析点")
	}
	current := imageFile{path: path, mtime: info.ModTime().UnixNano(), size: info.Size()}
	if current.id() != id {
		return errors.New("文件已变化，请重新扫描")
	}
	return nil
}

func recycleHRESULT(method string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s 未成功 (HRESULT 0x%08X)", method, uint32(hr))
	}
	return nil
}

type recycleCOM struct{ table *[3]uintptr }

func (c *recycleCOM) release() {
	syscall.SyscallN(c.table[2], uintptr(unsafe.Pointer(c)))
}

// 每项独立提交，避免批量操作的总 HRESULT 掩盖单项失败。
func recycleItem(path, kind string, verify func() error) error {
	if err := verify(); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var item, op *recycleCOM
	hr, _, _ := recycleParse.Call(uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&recycleItemIID)), uintptr(unsafe.Pointer(&item)))
	if err := recycleHRESULT("SHCreateItemFromParsingName", hr); err != nil {
		return err
	}
	if item == nil || item.table == nil {
		return errors.New("未获取到 Shell 文件对象")
	}
	defer item.release()
	hr, _, _ = recycleCreate.Call(uintptr(unsafe.Pointer(&recycleClass)), 0, 1,
		uintptr(unsafe.Pointer(&recycleOpIID)), uintptr(unsafe.Pointer(&op)))
	if err := recycleHRESULT("CoCreateInstance", hr); err != nil {
		return err
	}
	if op == nil || op.table == nil {
		return errors.New("未获取到 Shell 文件操作对象")
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	defer op.release()
	sink := &recycleSink{table: &recycleSinkTable, refs: 1}
	pin.Pin(sink)
	vt := (*[23]uintptr)(unsafe.Pointer(op.table))
	const (
		fofxRecycleOnDelete = 0x00080000
		fofxEarlyFailure    = 0x00100000
		fofNoUI             = 0x0614
		fofNoConnected      = 0x2000
	)
	hr, _, _ = syscall.SyscallN(vt[5], uintptr(unsafe.Pointer(op)),
		fofxRecycleOnDelete|fofxEarlyFailure|fofNoUI|fofNoConnected)
	if err := recycleHRESULT("SetOperationFlags", hr); err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(vt[18], uintptr(unsafe.Pointer(op)),
		uintptr(unsafe.Pointer(item)), uintptr(unsafe.Pointer(sink)))
	if err := recycleHRESULT("DeleteItem", hr); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(vt[21], uintptr(unsafe.Pointer(op)))
	if sink.veto {
		return errors.New("系统未提供回收操作，已拒绝删除")
	}
	if err := recycleHRESULT("PerformOperations", hr); err != nil {
		return err
	}
	var aborted int32
	hr, _, _ = syscall.SyscallN(vt[22], uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(&aborted)))
	if err := recycleHRESULT("GetAnyOperationsAborted", hr); err != nil {
		return err
	}
	if aborted != 0 {
		return errors.New("操作已中止")
	}
	if err := recycleHRESULT("PostDeleteItem", sink.result); err != nil {
		return err
	}
	if !sink.allowed || !sink.posted {
		return fmt.Errorf("系统未确认%s已移入回收站", kind)
	}
	if !sink.recycled {
		// 仅对明确的回收状态允许缺少 newItem，不能把跳过当作成功。
		if uint32(sink.result) != 0x00270008 || !sink.recycleFlag {
			return fmt.Errorf("系统未确认%s已移入回收站", kind)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("无法确认%s已从原路径移出", kind)
		}
	}
	return nil
}

// IFileOperationProgressSink：即使 Shell 重试，也绝不放行永久删除。
type recycleSink struct {
	table                   *[19]uintptr
	refs                    int32
	allowed, veto, recycled bool
	posted, recycleFlag     bool
	result                  uintptr
}

func (s *recycleSink) addRef() uintptr { return uintptr(atomic.AddInt32(&s.refs, 1)) }

func (s *recycleSink) query(iid *windows.GUID, out **recycleSink) uintptr {
	*out = nil
	if *iid != recycleUnknown && *iid != recycleSinkIID {
		return 0x80004002 // E_NOINTERFACE
	}
	s.addRef()
	*out = s
	return 0
}

const tsfDeleteRecycleIfPossible = 0x80

func (s *recycleSink) preDelete(flags, item uintptr) uintptr {
	if flags&tsfDeleteRecycleIfPossible == 0 || s.allowed || s.veto {
		s.veto = true
		return 0x80004004 // E_ABORT
	}
	s.allowed = true
	return 0
}

func (s *recycleSink) postDelete(flags, item, hr, newItem uintptr) uintptr {
	s.posted = true
	s.recycleFlag = flags&tsfDeleteRecycleIfPossible != 0
	s.result = hr
	s.recycled = newItem != 0
	return 0
}

// 保留各方法的参数个数，兼容 32 位 stdcall。
var recycleSinkTable = [19]uintptr{
	windows.NewCallback((*recycleSink).query),
	windows.NewCallback((*recycleSink).addRef),
	windows.NewCallback(func(s *recycleSink) uintptr { return uintptr(atomic.AddInt32(&s.refs, -1)) }),
	windows.NewCallback(func(uintptr) uintptr { return 0 }),                            // StartOperations
	windows.NewCallback(func(uintptr, uintptr) uintptr { return 0 }),                   // FinishOperations
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }), // Rename
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }),
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }), // Move
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }),
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }), // Copy
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }),
	windows.NewCallback((*recycleSink).preDelete),
	windows.NewCallback((*recycleSink).postDelete),
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }), // New
	windows.NewCallback(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 }),
	windows.NewCallback(func(uintptr, uintptr, uintptr) uintptr { return 0 }), // UpdateProgress
	windows.NewCallback(func(uintptr) uintptr { return 0 }),                   // ResetTimer
	windows.NewCallback(func(uintptr) uintptr { return 0 }),                   // PauseTimer
	windows.NewCallback(func(uintptr) uintptr { return 0 }),                   // ResumeTimer
}
