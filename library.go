package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

func openLibrary() (*sql.DB, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		base = filepath.Join(home, "AppData", "Local")
	}
	dir := filepath.Join(base, "LocalSnap")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建图库数据目录失败：%w", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "library.sqlite3"))
	if err != nil {
		return nil, fmt.Errorf("打开图库数据库失败：%w", err)
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		PRAGMA busy_timeout=5000;
		CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY, value TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS images (
			path TEXT PRIMARY KEY,
			favorite INTEGER NOT NULL DEFAULT 0,
			tags TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE IF NOT EXISTS gallery_order (
			root TEXT NOT NULL, kind TEXT NOT NULL,
			path TEXT NOT NULL, position INTEGER NOT NULL,
			PRIMARY KEY(root,kind,path)
		);
		CREATE INDEX IF NOT EXISTS gallery_order_path ON gallery_order(path);`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化图库数据库失败：%w", err)
	}
	return db, nil
}

func (a *App) Setting(key, value string) error {
	switch key {
	case "waterfall":
		switch value {
		case "1", "true":
			value = "1"
		case "0", "false":
			value = "0"
		default:
			return fmt.Errorf("无效的瀑布流设置")
		}
	case "ai_request":
		if value = strings.TrimSpace(value); value == "" {
			value = defaultRequest
		}
	default:
		return fmt.Errorf("不支持的设置项：%s", key)
	}
	return a.put(key, value)
}

func (a *App) put(key, value string) error {
	if a.dbErr != nil {
		return a.dbErr
	}
	_, err := a.db.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES (?,?)", key, value)
	if err != nil {
		return fmt.Errorf("保存设置失败：%w", err)
	}
	return nil
}

func (a *App) Favorite(paths []string, on bool) error {
	return a.update(paths, `INSERT INTO images(path,favorite) VALUES (?,?)
		ON CONFLICT(path) DO UPDATE SET favorite=excluded.favorite`, on)
}

func (a *App) Tags(paths []string, tags string) error {
	return a.update(paths, `INSERT INTO images(path,tags) VALUES (?,?)
		ON CONFLICT(path) DO UPDATE SET tags=excluded.tags`, tags)
}

func (a *App) update(paths []string, query string, value any) error {
	if a.dbErr != nil {
		return a.dbErr
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(abs, value); err != nil {
			return fmt.Errorf("保存图片信息失败：%w", err)
		}
	}
	return tx.Commit()
}

type ImageItem struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Favorite bool   `json:"favorite"`
	Tags     string `json:"tags"`
}

type ScanResult struct {
	Root  string      `json:"root"`
	Dirs  []string    `json:"dirs"`
	Items []ImageItem `json:"items"`
}

func directory(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("请选择目录")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("无法打开目录：%w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("不是目录：%s", abs)
	}
	return abs, nil
}

func isImage(name string) bool {
	_, supported := mediaTypes[strings.ToLower(filepath.Ext(name))]
	return supported
}

type imageFile struct {
	path        string
	mtime, size int64
}

func (f imageFile) id() string {
	b := make([]byte, 16+len(f.path))
	binary.LittleEndian.PutUint64(b, uint64(f.mtime))
	binary.LittleEndian.PutUint64(b[8:], uint64(f.size))
	copy(b[16:], f.path)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

func (a *App) Scan(root string) (ScanResult, error) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	out := ScanResult{Dirs: []string{}, Items: []ImageItem{}}
	if a.dbErr != nil {
		return out, a.dbErr
	}
	root, err := directory(root)
	if err != nil {
		return out, err
	}
	out.Root = root
	dirs := make(map[string]os.FileInfo)
	var files []imageFile
	// 复用目录列表作为扫描队列；Windows 目录枚举已包含文件时间和大小。
	for i := -1; i < len(out.Dirs); i++ {
		dir := root
		if i >= 0 {
			dir = out.Dirs[i]
		}
		d, err := os.Open(dir)
		if err != nil {
			if i < 0 {
				return out, fmt.Errorf("打开根目录失败：%w", err)
			}
			continue
		}
		info, statErr := d.Stat()
		entries, err := d.ReadDir(-1)
		d.Close()
		if err != nil && i < 0 {
			return out, fmt.Errorf("扫描根目录失败：%w", err)
		}
		if err == nil && statErr == nil {
			dirs[dir] = info
		}
		for _, e := range entries {
			// Windows 联接为 ModeIrregular，符号链接为 ModeSymlink。
			if e.Type() == os.ModeDir && !strings.HasPrefix(e.Name(), ".") {
				out.Dirs = append(out.Dirs, filepath.Join(dir, e.Name()))
			} else if e.Type().IsRegular() && isImage(e.Name()) {
				info, err := e.Info()
				if err == nil && info.Mode().IsRegular() {
					files = append(files, imageFile{filepath.Join(dir, e.Name()), info.ModTime().UnixNano(), info.Size()})
				}
			}
		}
	}
	images, folders, err := a.loadOrder(root)
	if err != nil {
		return out, fmt.Errorf("读取图库顺序失败：%w", err)
	}
	sort.Slice(out.Dirs, func(i, j int) bool {
		if x, y := folders[out.Dirs[i]], folders[out.Dirs[j]]; x != y {
			return y == 0 || x != 0 && x < y
		}
		return strings.ToLower(out.Dirs[i]) < strings.ToLower(out.Dirs[j])
	})
	sort.Slice(files, func(i, j int) bool {
		// 未排过序的新图片位置为 0，按原时间顺序置顶。
		if x, y := images[files[i].path], images[files[j].path]; x != y {
			return x < y
		}
		if files[i].mtime == files[j].mtime {
			return files[i].path > files[j].path
		}
		return files[i].mtime > files[j].mtime
	})
	media := make(map[string]string, len(files))
	index := make(map[string]int, len(files))
	out.Items = make([]ImageItem, len(files))
	for i, f := range files {
		id := f.id()
		out.Items[i] = ImageItem{ID: id, Path: f.path}
		media[id] = f.path
		index[f.path] = i
	}
	if err := a.loadMetadata(index, out.Items); err != nil {
		return out, fmt.Errorf("读取图片信息失败：%w", err)
	}
	if err := a.put("root", root); err != nil {
		return out, err
	}
	a.scanRoot = root
	a.scanDirPaths = out.Dirs
	a.scanDirs = dirs
	a.mediaMu.Lock()
	a.media = media
	a.mediaMu.Unlock()
	return out, nil
}

func (a *App) loadMetadata(index map[string]int, items []ImageItem) error {
	rows, err := a.db.Query("SELECT path,favorite,tags FROM images WHERE favorite<>0 OR tags<>''")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path, tags string
		var favorite int
		if err := rows.Scan(&path, &favorite, &tags); err != nil {
			return err
		}
		if i, ok := index[path]; ok {
			items[i].Favorite = favorite != 0
			items[i].Tags = tags
		}
	}
	return rows.Err()
}

func (a *App) mediaPath(id string) string {
	a.mediaMu.RLock()
	defer a.mediaMu.RUnlock()
	return a.media[id]
}
