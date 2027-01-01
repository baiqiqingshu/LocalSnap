package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	clipUser32     = windows.NewLazySystemDLL("user32.dll")
	clipKernel     = windows.NewLazySystemDLL("kernel32.dll")
	clipOpen       = clipUser32.NewProc("OpenClipboard")
	clipOpenWindow = clipUser32.NewProc("GetOpenClipboardWindow")
	clipClose      = clipUser32.NewProc("CloseClipboard")
	clipFormat     = clipUser32.NewProc("RegisterClipboardFormatW")
	clipData       = clipUser32.NewProc("GetClipboardData")
	clipSize       = clipKernel.NewProc("GlobalSize")
	clipLock       = clipKernel.NewProc("GlobalLock")
	clipUnlock     = clipKernel.NewProc("GlobalUnlock")
	clipQueryFile  = windows.NewLazySystemDLL("shell32.dll").NewProc("DragQueryFileW")
)

func saveClipboardImage(dir string, img image.Image) (string, error) {
	base := time.Now().Format("截图_20060102_150405.000")
	for i := 0; i < 1000; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s_%d", base, i)
		}
		path := filepath.Join(dir, name+".png")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("无法创建截图文件：%w", err)
		}
		err = png.Encode(f, img)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(path)
			return "", fmt.Errorf("写入截图失败：%w", err)
		}
		return path, nil
	}
	return "", errors.New("同名截图过多，无法生成新文件名")
}

// 调用者须锁定 OS 线程，并在成功后于同一线程关闭剪贴板。
func openClipboardWithRetry(hwnd uintptr) error {
	for delay := 10 * time.Millisecond; ; delay *= 2 {
		ok, _, err := clipOpen.Call(hwnd)
		if ok != 0 {
			return nil
		}
		if delay <= 80*time.Millisecond {
			time.Sleep(delay)
			continue
		}

		window, pid := clipboardOpener()
		if pid != 0 {
			name := clipboardProcessName(pid)
			// 查询进程名期间剪贴板可能已被关闭或换手。
			if w, p := clipboardOpener(); w == window && p == pid {
				if name != "" {
					return fmt.Errorf("无法打开剪贴板，当前由 %s（PID %d）打开：%w", name, pid, err)
				}
				return fmt.Errorf("无法打开剪贴板，当前由进程 PID %d 打开：%w", pid, err)
			}
		}
		return fmt.Errorf("无法打开剪贴板，请稍后重试：%w", err)
	}
}

func clipboardOpener() (uintptr, uint32) {
	window, _, _ := clipOpenWindow.Call()
	if window == 0 {
		return 0, 0
	}
	var pid uint32
	if tid, err := windows.GetWindowThreadProcessId(windows.HWND(window), &pid); err != nil || tid == 0 {
		return 0, 0
	}
	return window, pid
}

func clipboardProcessName(pid uint32) string {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(process)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(process, 0, &buf[0], &size); err != nil || size == 0 {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:size]))
}

// 仅在读取期间持锁；调用 Import 获取 scanMu 前必须关闭剪贴板并释放 clipboardMu。
func (a *App) readClipboard() ([]string, image.Image, error) {
	a.clipboardMu.Lock()
	defer a.clipboardMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := openClipboardWithRetry(0); err != nil {
		return nil, nil, err
	}
	defer clipClose.Call()

	const cfHDROP = 15
	if h, _, _ := clipData.Call(cfHDROP); h != 0 {
		paths, err := clipboardPaths(h)
		return paths, nil, err
	}
	img, err := readClipboardImage()
	return nil, img, err
}

func clipboardPaths(h uintptr) ([]string, error) {
	size, _, _ := clipSize.Call(h)
	if size < 20 || size > 4<<20 {
		return nil, errors.New("剪贴板文件列表大小无效")
	}
	count, _, _ := clipQueryFile.Call(h, 0xffffffff, 0, 0)
	if count == 0 || count > 4096 {
		return nil, errors.New("剪贴板文件列表为空或超过 4096 项")
	}
	paths := make([]string, 0, count)
	// 预留额外字符，避免将截断的路径交给 Import。
	buf := make([]uint16, 32769)
	for i := uintptr(0); i < count; i++ {
		n, _, _ := clipQueryFile.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || n >= 32768 {
			return nil, fmt.Errorf("剪贴板中第 %d 个文件路径无效或过长", i+1)
		}
		paths = append(paths, windows.UTF16ToString(buf[:n]))
	}
	return paths, nil
}

func readClipboardImage() (image.Image, error) {
	var formats []uintptr
	for _, name := range []string{"PNG", "image/png"} {
		p, _ := windows.UTF16PtrFromString(name)
		id, _, _ := clipFormat.Call(uintptr(unsafe.Pointer(p)))
		if id != 0 {
			formats = append(formats, id)
		}
	}
	const cfDIB, cfDIBV5 = 8, 17
	last := errors.New("剪贴板中没有可粘贴的文件或图片")
	for _, id := range append(formats, cfDIB, cfDIBV5) {
		h, _, _ := clipData.Call(id)
		if h == 0 {
			continue
		}
		img, err := decodeClipHandle(h, id != cfDIB && id != cfDIBV5)
		if err == nil {
			return img, nil
		}
		last = err
	}
	return nil, last
}

func validClipSize(w, h int64) bool {
	return w > 0 && h > 0 && w <= 32768 && h <= 32768 && w*h <= 64<<20
}

func decodeClipHandle(h uintptr, isPNG bool) (image.Image, error) {
	n, _, _ := clipSize.Call(h)
	if n == 0 || n > 300<<20 {
		return nil, errors.New("剪贴板图片数据为空或过大")
	}
	ptr, _, err := clipLock.Call(h)
	if ptr == 0 {
		return nil, fmt.Errorf("无法锁定剪贴板图片：%w", err)
	}
	defer clipUnlock.Call(h)
	data := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(n))
	if !isPNG {
		return decodeClipDIB(data)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("PNG 文件头无效：%w", err)
	}
	if !validClipSize(int64(cfg.Width), int64(cfg.Height)) {
		return nil, errors.New("PNG 图片尺寸超出限制")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("PNG 图片解码失败：%w", err)
	}
	return img, nil
}

func decodeClipDIB(data []byte) (image.Image, error) {
	if len(data) < 40 {
		return nil, errors.New("剪贴板位图头不完整")
	}
	le := binary.LittleEndian
	offset := int64(le.Uint32(data))
	if offset < 40 || offset > int64(len(data)) {
		return nil, errors.New("剪贴板位图头长度无效")
	}
	w := int64(int32(le.Uint32(data[4:])))
	h := int64(int32(le.Uint32(data[8:])))
	topDown := h < 0
	if topDown {
		h = -h
	}
	if !validClipSize(w, h) {
		return nil, errors.New("剪贴板位图尺寸无效或过大")
	}
	bits := le.Uint16(data[14:])
	compression := le.Uint32(data[16:])
	if le.Uint16(data[12:]) != 1 || (bits != 24 && bits != 32) ||
		(compression != 0 && compression != 3) {
		return nil, errors.New("仅支持 24 位或 32 位未压缩截图")
	}
	// BI_BITFIELDS 的 RGB 掩码紧跟 40 字节头，或包含在扩展头中。
	if compression == 3 {
		if offset == 40 {
			offset += 12
		}
		if offset < 52 || len(data) < 52 || le.Uint32(data[40:]) != 0xff0000 ||
			le.Uint32(data[44:]) != 0xff00 || le.Uint32(data[48:]) != 0xff {
			return nil, errors.New("不支持该位图的颜色掩码")
		}
	}
	offset += int64(le.Uint32(data[32:])) * 4
	step := int(bits / 8)
	stride := (w*int64(step) + 3) &^ 3
	if offset+stride*h > int64(len(data)) {
		return nil, errors.New("剪贴板位图像素数据不完整")
	}
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	for y := 0; y < int(h); y++ {
		row := y
		if !topDown {
			row = int(h) - 1 - y
		}
		src := data[offset+int64(row)*stride:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < int(w); x++ {
			s, d := x*step, x*4
			// 截图的 BGRX 保留字节常为零，不能当作透明度。
			dst[d], dst[d+1], dst[d+2], dst[d+3] = src[s+2], src[s+1], src[s], 255
		}
	}
	return img, nil
}
