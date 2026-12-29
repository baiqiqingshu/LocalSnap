package main

import (
	"context"
	"sync/atomic"
	"unsafe"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

var (
	trayUser32   = windows.NewLazySystemDLL("user32.dll")
	trayControls = windows.NewLazySystemDLL("comctl32.dll")
	trayNotify   = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	trayPost     = trayUser32.NewProc("PostMessageW")
)

const (
	trayStart = 0x8001 + iota // WM_APP + 1
	trayEvent
	trayHide
)

// NOTIFYICONDATAW
type trayIconData struct {
	size               uint32
	window             uintptr
	id, flags, message uint32
	icon               uintptr
	tip                [128]uint16
	state, stateMask   uint32
	info               [256]uint16
	version            uint32
	infoTitle          [64]uint16
	infoFlags          uint32
	guid               windows.GUID
	balloonIcon        uintptr
}

type systemTray struct {
	data    trayIconData
	taskbar uintptr
	startup chan context.Context
	ctx     context.Context
	active  atomic.Bool
}

// Wails 的主线程已锁定，复用其消息循环。使用隐藏顶层窗口接收 Explorer 广播。
func newSystemTray() *systemTray {
	t := &systemTray{startup: make(chan context.Context, 1)}
	module, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	if module == 0 {
		return t
	}
	// Wails 打包的 EXE 图标资源 ID 为 3。LoadIconW 返回共享图标。
	t.data.icon, _, _ = trayUser32.NewProc("LoadIconW").Call(module, 3)
	t.taskbar, _, _ = trayUser32.NewProc("RegisterWindowMessageW").Call(
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("TaskbarCreated"))))
	if t.data.icon == 0 || t.taskbar == 0 {
		return t
	}
	hwnd, _, _ := trayUser32.NewProc("CreateWindowExW").Call(0,
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("STATIC"))), 0, 0x80000000, // WS_POPUP
		0, 0, 0, 0, 0, 0, module, 0)
	if hwnd == 0 {
		return t
	}
	ok, _, _ := trayControls.NewProc("SetWindowSubclass").Call(hwnd, windows.NewCallback(t.windowProc), 1, 0)
	if ok == 0 {
		trayUser32.NewProc("DestroyWindow").Call(hwnd)
		return t
	}
	t.data.window = hwnd
	t.data.size = uint32(unsafe.Sizeof(t.data))
	t.data.id = 1
	t.data.flags = 7 // NIF_MESSAGE | NIF_ICON | NIF_TIP
	t.data.message = trayEvent
	copy(t.data.tip[:], windows.StringToUTF16("LocalSnap"))
	return t
}

func (t *systemTray) start(ctx context.Context) {
	if t.data.window != 0 {
		t.startup <- ctx
		trayPost.Call(t.data.window, trayStart, 0, 0)
	}
}

func (t *systemTray) beforeClose(context.Context) bool {
	if !t.active.Load() {
		return false
	}
	ok, _, _ := trayPost.Call(t.data.window, trayHide, 0, 0)
	return ok != 0
}

func (t *systemTray) notify(action uintptr) bool {
	ok, _, _ := trayNotify.Call(action, uintptr(unsafe.Pointer(&t.data)))
	return ok != 0
}

func (t *systemTray) destroy() {
	if t.data.window != 0 {
		t.active.Store(false)
		t.notify(2) // NIM_DELETE
		trayUser32.NewProc("DestroyWindow").Call(t.data.window)
	}
}

func (t *systemTray) windowProc(hwnd, msg, w, l, id, ref uintptr) uintptr {
	switch msg {
	case trayStart:
		select {
		case t.ctx = <-t.startup:
			t.active.Store(t.notify(0)) // NIM_ADD
		default:
		}
	case t.taskbar:
		// Explorer 重启后重新注册。若失败，恢复窗口，避免应用无法访问。
		if t.ctx == nil {
			return 0
		}
		ok := t.notify(0) || t.notify(1) // NIM_ADD / NIM_MODIFY
		t.active.Store(ok)
		if !ok {
			runtime.WindowShow(t.ctx)
		}
	case trayHide:
		if t.active.Load() {
			runtime.WindowHide(t.ctx)
		}
	case trayEvent:
		if !t.active.Load() || w != uintptr(t.data.id) {
			return 0
		}
		switch l {
		case 0x202: // WM_LBUTTONUP
			runtime.WindowShow(t.ctx)
		case 0x205: // WM_RBUTTONUP
			t.menu()
		}
	case 0x10: // WM_CLOSE：不允许单独关闭托盘窗口
	default:
		result, _, _ := trayControls.NewProc("DefSubclassProc").Call(hwnd, msg, w, l)
		return result
	}
	return 0
}

func (t *systemTray) menu() {
	var point struct{ x, y int32 }
	ok, _, _ := trayUser32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	if ok == 0 {
		return
	}
	menu, _, _ := trayUser32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer trayUser32.NewProc("DestroyMenu").Call(menu)
	for i, label := range []string{"显示", "退出"} {
		trayUser32.NewProc("AppendMenuW").Call(menu, 0, uintptr(i+1),
			uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(label))))
	}
	trayUser32.NewProc("SetForegroundWindow").Call(t.data.window)
	cmd, _, _ := trayUser32.NewProc("TrackPopupMenu").Call(menu, 0x102, // TPM_RETURNCMD | TPM_RIGHTBUTTON
		uintptr(point.x), uintptr(point.y), 0, t.data.window, 0)
	trayPost.Call(t.data.window, 0, 0, 0) // WM_NULL，使菜单在失焦时正确消失
	switch cmd {
	case 1:
		runtime.WindowShow(t.ctx)
	case 2:
		t.active.Store(false)
		runtime.Quit(t.ctx)
	}
}
