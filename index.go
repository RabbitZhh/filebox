package main

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// fileIndex 每用户一份的内存文件索引(默认关闭)。
// 首次搜索时懒加载构建, 之后按 rebuild_hours 周期重建。
type indexedEntry struct {
	RelPath string
	Name    string
	IsDir   bool
	Size    int64
	Mtime   int64
}

type fileIndex struct {
	user    *UserConfig
	mu      sync.RWMutex
	built   bool
	builtAt time.Time
	count   int
	byName  map[string][]indexedEntry // 小写文件名 -> 条目
}

func newFileIndex(u *UserConfig) *fileIndex {
	return &fileIndex{user: u, byName: make(map[string][]indexedEntry)}
}

func (idx *fileIndex) ensureBuilt() {
	idx.mu.RLock()
	built := idx.built
	idx.mu.RUnlock()
	if !built {
		idx.rebuild()
	}
}

func (idx *fileIndex) rebuild() {
	start := time.Now()
	byName := make(map[string][]indexedEntry)
	count := 0
	_ = filepath.WalkDir(idx.user.Root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 跳过无权限/已删除的条目
		}
		if p == idx.user.Root {
			return nil
		}
		name := d.Name()
		if d.IsDir() && name == trashDirName {
			return filepath.SkipDir
		}
		count++
		e := indexedEntry{RelPath: absToRel(idx.user, p), Name: name, IsDir: d.IsDir()}
		if fi, err := d.Info(); err == nil {
			e.Size = fi.Size()
			e.Mtime = fi.ModTime().Unix()
		}
		key := strings.ToLower(name)
		byName[key] = append(byName[key], e)
		return nil
	})
	idx.mu.Lock()
	idx.byName = byName
	idx.count = count
	idx.built = true
	idx.builtAt = time.Now()
	idx.mu.Unlock()
	log.Printf("索引: 用户 %s 构建完成, %d 个条目, 耗时 %v",
		idx.user.Username, count, time.Since(start).Round(time.Millisecond))
}

// search 在索引中做大小写不敏感的子串匹配。
func (idx *fileIndex) search(qLower string, maxResults int) []searchHit {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	hits := make([]searchHit, 0, 64)
	for key, entries := range idx.byName {
		if !strings.Contains(key, qLower) {
			continue
		}
		for _, e := range entries {
			hits = append(hits, searchHit{
				Path: e.RelPath, Name: e.Name, IsDir: e.IsDir,
				Size: e.Size, Mtime: e.Mtime,
			})
			if len(hits) >= maxResults {
				sort.Slice(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })
				return hits
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })
	return hits
}

// rebuildIndexLoop 索引开启时周期性重建所有用户的索引。
func (app *App) rebuildIndexLoop() {
	interval := time.Duration(*app.Cfg.Index.RebuildHours) * time.Hour
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		for _, u := range app.Cfg.Users {
			if idx := app.Indexes[u.Username]; idx != nil {
				idx.rebuild()
			}
		}
	}
}