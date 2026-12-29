package main

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	hwndMessage   = ^uintptr(2) // HWND_MESSAGE = (HWND)-3
)

var (
	clipCreateWindow  = clipUser32.NewProc("CreateWindowExW")
	clipDestroyWindow = clipUser32.NewProc("DestroyWindow")
	clipEmpty         = clipUser32.NewProc("EmptyClipboard")
	clipSetData       = clipUser32.NewProc("SetClipboardData")
	clipAlloc         = clipKernel.NewProc("GlobalAlloc")
	clipFree          = clipKernel.NewProc("GlobalFree")
)

func copyClipboardText(text string) (err error) {
	text = strings.NewReplacer("\r\n", "\r\n", "\r", "\r\n", "\n", "\r\n").Replace(text)
	want, err := windows.UTF16FromString(text)
	if err != nil {
		return errors.New("无法复制文字：文本中含有 NUL 字符")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd, _, callErr := clipCreateWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0,
		0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		return fmt.Errorf("无法创建剪贴板所有者窗口：%w", callErr)
	}
	defer clipDestroyWindow.Call(hwnd)

	h, _, callErr := clipAlloc.Call(gmemMoveable, uintptr(len(want))*2)
	if h == 0 {
		return fmt.Errorf("无法分配剪贴板文本内存：%w", callErr)
	}
	defer func() {
		if h != 0 {
			clipFree.Call(h)
		}
	}()
	ptr, _, callErr := clipLock.Call(h)
	if ptr == 0 {
		return fmt.Errorf("无法锁定剪贴板文本内存：%w", callErr)
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(want)), want)
	if err := unlockClipboardText(h); err != nil {
		return err
	}

	if err := openClipboardWithRetry(hwnd); err != nil {
		return err
	}
	defer func() {
		if ok, _, e := clipClose.Call(); ok == 0 {
			err = errors.Join(err, fmt.Errorf("关闭剪贴板失败：%w", e))
		}
	}()
	if ok, _, e := clipEmpty.Call(); ok == 0 {
		return fmt.Errorf("写入文字失败，无法清空剪贴板：%w", e)
	}
	if result, _, e := clipSetData.Call(cfUnicodeText, h); result == 0 {
		return fmt.Errorf("写入剪贴板文字失败：%w", e)
	}
	h = 0 // SetClipboardData 成功后由系统管理内存。
	if err := verifyClipboardText(want); err != nil {
		return fmt.Errorf("文字已写入，但剪贴板回读校验失败：%w", err)
	}
	return nil
}

func unlockClipboardText(h uintptr) error {
	// 最后一次解锁成功时，GlobalUnlock 返回零且错误码为 ERROR_SUCCESS。
	if remaining, _, err := clipUnlock.Call(h); remaining == 0 && err != windows.ERROR_SUCCESS {
		return fmt.Errorf("无法解锁剪贴板文本内存：%w", err)
	}
	return nil
}

func verifyClipboardText(want []uint16) error {
	h, _, err := clipData.Call(cfUnicodeText)
	if h == 0 {
		return fmt.Errorf("无法读取 Unicode 文本：%w", err)
	}
	// GlobalSize 可能包含分配器的填充，只比较含终止 NUL 的预期长度。
	size, _, _ := clipSize.Call(h)
	if size/2 < uintptr(len(want)) {
		return errors.New("文本数据不完整")
	}
	ptr, _, err := clipLock.Call(h)
	if ptr == 0 {
		return fmt.Errorf("无法锁定回读文本：%w", err)
	}
	match := slices.Equal(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(want)), want)
	if err := unlockClipboardText(h); err != nil {
		return err
	}
	if !match {
		return errors.New("回读文字与写入内容不一致")
	}
	return nil
}
