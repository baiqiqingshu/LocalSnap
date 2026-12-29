package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

type ImportResult struct {
	Paths  []string `json:"paths"`
	Errors []string `json:"errors"`
}

func (a *App) Import(folder string, paths []string) (ImportResult, error) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	out := ImportResult{Paths: []string{}, Errors: []string{}}
	folder = filepath.Clean(folder)
	scanned, ok := a.scanDirs[folder]
	if !ok {
		return out, fmt.Errorf("请选择当前图库中已扫描的目录")
	}
	dest, err := os.OpenRoot(folder)
	if err != nil {
		return out, fmt.Errorf("无法打开导入目录：%w", err)
	}
	defer dest.Close()
	if info, err := dest.Stat("."); err != nil || !os.SameFile(scanned, info) {
		return out, fmt.Errorf("导入目录已变化，请重新扫描")
	}
	for _, path := range paths {
		name, err := importImage(dest, path)
		if err != nil {
			out.Errors = append(out.Errors, fmt.Sprintf("%s：%v", path, err))
			continue
		}
		out.Paths = append(out.Paths, filepath.Join(folder, name))
	}
	return out, nil
}

func importImage(dest *os.Root, path string) (string, error) {
	drive := filepath.VolumeName(path)
	if len(drive) != 2 || !filepath.IsAbs(path) || strings.Contains(path[2:], ":") {
		return "", fmt.Errorf("仅支持本地文件")
	}
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return "", fmt.Errorf("无效的本地路径")
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
	default:
		return "", fmt.Errorf("仅支持本地磁盘中的文件")
	}
	base := filepath.Base(path)
	if !filepath.IsLocal(base) || !isImage(base) {
		return "", fmt.Errorf("不支持的图片格式")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("无法读取文件信息：%w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("只能导入普通图片文件")
	}
	src, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("无法打开图片：%w", err)
	}
	defer src.Close()
	info, err = src.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("无法确认图片文件类型")
	}
	ext := filepath.Ext(base)
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s_%d%s", strings.TrimSuffix(base, ext), i, ext)
		}
		if existing, err := dest.Lstat(name); err == nil {
			if existing.Mode().IsRegular() && os.SameFile(info, existing) {
				return name, nil
			}
			continue
		}
		dst, err := dest.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("创建图片失败：%w", err)
		}
		_, err = io.Copy(dst, src)
		if closeErr := dst.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			dest.Remove(name)
			return "", fmt.Errorf("复制图片失败：%w", err)
		}
		return name, nil
	}
}
