package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

func validMoveName(name string) bool {
	return utf8.ValidString(name) && filepath.IsLocal(name) &&
		!strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ") &&
		!strings.ContainsAny(name, `\/:*?"<>|`) &&
		strings.IndexFunc(name, func(r rune) bool { return r < 32 }) < 0 &&
		len(utf16.Encode([]rune(name))) <= 255
}

// 用句柄取得文件身份，避免移动后 os.SameFile 再通过旧路径查询文件 ID。
func openMoveEntry(path string) (*os.File, os.FileInfo, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("无法打开 %s：%w", path, err)
	}
	f := os.NewFile(uintptr(h), path)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		f.Close()
		return nil, nil, fmt.Errorf("不支持联接或重解析点：%s", path)
	}
	return f, info, nil
}

func moveInfo(path string) (os.FileInfo, error) {
	f, info, err := openMoveEntry(path)
	if err != nil {
		return nil, err
	}
	f.Close()
	return info, nil
}

// 从卷根到源/目标父目录逐级打开，不共享删除权限，防止操作期间祖先被替换。
type moveDirs map[string]*os.File

func (dirs moveDirs) close() {
	for _, f := range dirs {
		f.Close()
	}
}

func (dirs moveDirs) pin(a *App, path string) error {
	root := a.scanRoot
	if a.scanDirs[path] == nil || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		len(filepath.VolumeName(path)) != 2 || !filepath.IsAbs(root) ||
		(path != root && !strings.HasPrefix(path, strings.TrimSuffix(root, `\`)+`\`)) {
		return errors.New("请选择当前图库中已扫描的本地目录")
	}
	drive, err := windows.UTF16PtrFromString(path[:3])
	if err != nil {
		return err
	}
	// 所有路径均在同一本地盘符下，并逐级拒绝卷挂载点，避免 MoveFile 跨卷复制。
	switch windows.GetDriveType(drive) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
	default:
		return errors.New("只支持本地可写磁盘")
	}
	dir := path[:3]
	for {
		if dirs[dir] == nil {
			f, info, err := openMoveEntry(dir)
			if err != nil {
				return err
			}
			dirs[dir] = f
			if !info.IsDir() || (len(dir) >= len(root) && (a.scanDirs[dir] == nil || !os.SameFile(info, a.scanDirs[dir]))) {
				return fmt.Errorf("目录已变化，请重新扫描：%s", dir)
			}
		}
		if dir == path {
			return nil
		}
		part, _, _ := strings.Cut(strings.TrimPrefix(path[len(dir):], `\`), `\`)
		if !validMoveName(part) {
			return fmt.Errorf("不支持的目录名：%s", part)
		}
		dir = filepath.Join(dir, part)
	}
}

func (a *App) CreateFolder(parent, name string) (string, error) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if !validMoveName(name) {
		return "", errors.New("无效的文件夹名称")
	}
	dirs := moveDirs{}
	defer dirs.close()
	if err := dirs.pin(a, parent); err != nil {
		return "", err
	}
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0755); err != nil {
		return "", fmt.Errorf("创建文件夹失败：%w", err)
	}
	return path, nil
}

type moveEntry struct {
	from, to string
	info     os.FileInfo
}

func (m moveEntry) verify(path string) error {
	info, err := moveInfo(path)
	if err != nil {
		return err
	}
	if !os.SameFile(m.info, info) || (!info.IsDir() && (info.Size() != m.info.Size() || !info.ModTime().Equal(m.info.ModTime()))) {
		return fmt.Errorf("文件或目录已变化：%s", path)
	}
	return nil
}

func (m moveEntry) rename() error {
	from, err := windows.UTF16PtrFromString(m.from)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(m.to)
	if err != nil {
		return err
	}
	if err := m.verify(m.from); err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}

func rollbackMoves(done []moveEntry, cause error) error {
	if len(done) == 0 {
		return cause
	}
	var failures []error
	for i := len(done) - 1; i >= 0; i-- {
		m := done[i]
		back := moveEntry{m.to, m.from, m.info}
		if err := back.rename(); err != nil {
			failures = append(failures, fmt.Errorf("%s → %s：%w", m.to, m.from, err))
		}
	}
	if len(failures) != 0 {
		return fmt.Errorf("%w；回滚不完整，请检查以下路径并重新扫描：\n%w", cause, errors.Join(failures...))
	}
	return fmt.Errorf("%w；已回滚所有移动", cause)
}

func (a *App) applyMoves(plan []moveEntry) error {
	if len(plan) == 0 {
		return nil
	}
	names := make(map[string]bool)
	changes := make(map[string]string, len(plan))
	for _, m := range plan {
		key := strings.ToUpper(m.to)
		if names[key] {
			return fmt.Errorf("选中的图片存在重名：%s", filepath.Base(m.to))
		}
		names[key] = true
		changes[m.from] = m.to
		if _, err := os.Lstat(m.to); err == nil {
			// 仅改大小写时，目标仍指向源项，由 MoveFile 直接重命名。
			if !strings.EqualFold(m.from, m.to) || m.verify(m.to) != nil {
				return fmt.Errorf("目标已存在：%s", m.to)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("检查目标失败：%w", err)
		}
	}
	for i, m := range plan {
		if err := m.rename(); err != nil {
			return rollbackMoves(plan[:i], fmt.Errorf("移动 %s 到 %s 失败：%w", m.from, m.to, err))
		}
		if err := m.verify(m.to); err != nil {
			return rollbackMoves(plan[:i+1], err)
		}
	}
	if err := a.remapMoved(changes); err != nil {
		return rollbackMoves(plan, fmt.Errorf("更新图库数据库失败：%w", err))
	}
	return nil
}

func (a *App) MoveImages(ids []string, target string) ([]string, error) {
	return a.moveImages(ids, target, "")
}

func (a *App) RenameImage(id, stem string) (string, error) {
	if strings.TrimSpace(stem) == "" || !validMoveName(stem) {
		return "", errors.New("无效的图片名称")
	}
	paths, err := a.moveImages([]string{id}, "", stem)
	if err != nil {
		return "", err
	}
	return paths[0], nil
}

func (a *App) moveImages(ids []string, target, stem string) ([]string, error) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if len(ids) == 0 {
		return nil, errors.New("未选择图片")
	}
	dirs := moveDirs{}
	defer dirs.close()
	if stem == "" {
		if err := dirs.pin(a, target); err != nil {
			return nil, err
		}
	}
	var plan []moveEntry
	seen := make(map[string]bool)
	paths := make([]string, 0, len(ids))
	for _, id := range ids {
		path := a.mediaPath(id)
		name := filepath.Base(path)
		if path == "" || !validMoveName(name) || !isImage(name) || filepath.Clean(path) != path {
			return nil, errors.New("请选择当前扫描中的有效图片")
		}
		if err := dirs.pin(a, filepath.Dir(path)); err != nil {
			return nil, err
		}
		info, err := moveInfo(path)
		if err != nil {
			return nil, err
		}
		current := imageFile{path: path, mtime: info.ModTime().UnixNano(), size: info.Size()}
		if !info.Mode().IsRegular() || current.id() != id {
			return nil, fmt.Errorf("图片已变化，请重新扫描：%s", path)
		}
		if stem != "" {
			target = filepath.Dir(path)
			name = stem + filepath.Ext(name)
			if !validMoveName(name) {
				return nil, errors.New("无效的图片名称")
			}
		}
		dest := filepath.Join(target, name)
		paths = append(paths, dest)
		if path != dest && !seen[path] {
			plan = append(plan, moveEntry{path, dest, info})
			seen[path] = true
		}
	}
	if err := a.applyMoves(plan); err != nil {
		return nil, err
	}
	return paths, nil
}

func (a *App) MoveFolder(source, target string) (string, error) {
	return a.moveFolder(source, target, filepath.Base(source))
}

func (a *App) RenameFolder(source, name string) (string, error) {
	if strings.TrimSpace(name) == "" || !validMoveName(name) {
		return "", errors.New("无效的文件夹名称")
	}
	return a.moveFolder(source, filepath.Dir(source), name)
}

func (a *App) moveFolder(source, target, name string) (string, error) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if source == a.scanRoot || a.scanDirs[source] == nil || !validMoveName(filepath.Base(source)) ||
		filepath.Clean(source) != source || source == target || strings.HasPrefix(target, source+`\`) {
		return "", errors.New("不能移动根目录、未扫描目录，或移动到自身及子目录")
	}
	dirs := moveDirs{}
	defer dirs.close()
	if err := dirs.pin(a, filepath.Dir(source)); err != nil {
		return "", err
	}
	if err := dirs.pin(a, target); err != nil {
		return "", err
	}
	info, err := moveInfo(source)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !os.SameFile(info, a.scanDirs[source]) {
		return "", errors.New("源目录已变化，请重新扫描")
	}
	dest := filepath.Join(target, name)
	if dest == source {
		return source, nil
	}
	if err := a.applyMoves([]moveEntry{{source, dest, info}}); err != nil {
		return "", err
	}
	return dest, nil
}
