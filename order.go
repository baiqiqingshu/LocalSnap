package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
)

func (a *App) SaveOrder(kind string, paths []string) error {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	if a.dbErr != nil {
		return a.dbErr
	}
	if a.scanRoot == "" {
		return fmt.Errorf("请先扫描图库")
	}

	// 仅接受本次扫描返回的全量绝对路径，不能重复或混入其他图库的路径。
	current := slices.Values(a.scanDirPaths)
	switch kind {
	case "images":
		current = maps.Values(a.media)
	case "dirs":
	default:
		return fmt.Errorf("无效的排序类别：%s", kind)
	}
	remaining := make(map[string]bool, len(paths))
	for path := range current {
		remaining[path] = true
	}
	for _, path := range paths {
		if !remaining[path] {
			return fmt.Errorf("路径重复或不在当前扫描中：%s", path)
		}
		delete(remaining, path)
	}
	if len(remaining) != 0 {
		return fmt.Errorf("排序列表不完整，请重新扫描")
	}

	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM gallery_order WHERE root=? AND kind=?", a.scanRoot, kind); err != nil {
		return err
	}
	stmt, err := tx.Prepare("INSERT INTO gallery_order(root,kind,path,position) VALUES (?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, path := range paths {
		if _, err := stmt.Exec(a.scanRoot, kind, path, i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (a *App) loadOrder(root string) (map[string]int, map[string]int, error) {
	rows, err := a.db.Query("SELECT kind,path,position FROM gallery_order WHERE root=?", root)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	images, dirs := make(map[string]int), make(map[string]int)
	for rows.Next() {
		var kind, path string
		var position int
		if err := rows.Scan(&kind, &path, &position); err != nil {
			return nil, nil, err
		}
		if kind == "images" {
			images[path] = position
		} else {
			dirs[path] = position
		}
	}
	return images, dirs, rows.Err()
}

// 调用方已持有 scanMu。先暂存所有源路径，再清理目标残留，避免覆盖同批移动的标记。
func (a *App) remapMoved(changes map[string]string) error {
	if a.dbErr != nil || len(changes) == 0 {
		return a.dbErr
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, field := range []struct{ table, column string }{
		{"images", "path"}, {"gallery_order", "path"}, {"gallery_order", "root"},
	} {
		// 二进制索引范围仅匹配分隔符开头的后缀，不把路径中的 %、_ 当作通配符。
		where := fmt.Sprintf(" WHERE %[1]s=?1 OR (%[1]s>=?2 AND %[1]s<?3)", field.column)
		move, err := tx.Prepare(fmt.Sprintf("UPDATE %s SET %s=?4||substr(%s,length(?1)+1)", field.table, field.column, field.column) + where)
		if err != nil {
			return err
		}
		defer move.Close()
		clearTarget, err := tx.Prepare("DELETE FROM " + field.table + where)
		if err != nil {
			return err
		}
		defer clearTarget.Close()
		const low, high = string(filepath.Separator), string(filepath.Separator + 1)
		for old := range changes {
			if _, err := move.Exec(old, old+low, old+high, ":"+old); err != nil {
				return err
			}
		}
		for old, dest := range changes {
			if _, err := clearTarget.Exec(dest, dest+low, dest+high); err != nil {
				return err
			}
			tmp := ":" + old
			if _, err := move.Exec(tmp, tmp+low, tmp+high, dest); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
