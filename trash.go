package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// trashMeta 回收站条目元数据, 持久化在 <root>/.trash/index.json。
type trashMeta struct {
	ID        string `json:"id"`
	OrigPath  string `json:"origPath"` // 用户目录内的相对路径, 如 /文档/a.txt
	Name      string `json:"name"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size"`
	DeletedAt int64  `json:"deletedAt"` // Unix 秒
}

type trashStore struct {
	mu    sync.Mutex
	root  string // <userRoot>/.trash
	items map[string]*trashMeta
}

func loadTrashStore(u *UserConfig) (*trashStore, error) {
	root := filepath.Join(u.Root, trashDirName)
	storeDir := filepath.Join(root, "store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return nil, err
	}
	ts := &trashStore{root: root, items: make(map[string]*trashMeta)}
	data, err := os.ReadFile(filepath.Join(root, "index.json"))
	if err == nil {
		var items []*trashMeta
		if json.Unmarshal(data, &items) == nil {
			for _, it := range items {
				if it != nil && it.ID != "" {
					ts.items[it.ID] = it
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return ts, nil
}

func (ts *trashStore) metaFile() string {
	return filepath.Join(ts.root, "index.json")
}

func (ts *trashStore) storePath(id string) string {
	return filepath.Join(ts.root, "store", id)
}

// persistLocked 原子写回 index.json, 调用前必须持有锁。
func (ts *trashStore) persistLocked() error {
	items := make([]*trashMeta, 0, len(ts.items))
	for _, it := range ts.items {
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].DeletedAt < items[j].DeletedAt })
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	tmp := ts.metaFile() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, ts.metaFile())
}

func trashRandID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%d_%s", time.Now().UnixNano(), hex.EncodeToString(b))
}

// addToTrash 把 abs 路径的文件/目录移入回收站。
func (ts *trashStore) addToTrash(u *UserConfig, abs string) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	info, err := os.Lstat(abs)
	if err != nil {
		return "", fmt.Errorf("文件不存在")
	}
	id := trashRandID()
	destDir := filepath.Join(ts.storePath(id))
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(destDir, filepath.Base(abs))
	if err := os.Rename(abs, dest); err != nil {
		return "", fmt.Errorf("移入回收站失败: %w", err)
	}
	ts.items[id] = &trashMeta{
		ID:        id,
		OrigPath:  absToRel(u, abs),
		Name:      filepath.Base(abs),
		IsDir:     info.IsDir(),
		Size:      info.Size(),
		DeletedAt: time.Now().Unix(),
	}
	if err := ts.persistLocked(); err != nil {
		log.Printf("警告: 用户 %s 回收站索引写盘失败: %v", u.Username, err)
	}
	return id, nil
}

func (ts *trashStore) list() []trashMeta {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := make([]trashMeta, 0, len(ts.items))
	for id, it := range ts.items {
		if _, err := os.Lstat(filepath.Join(ts.storePath(id), it.Name)); err != nil {
			continue // 存储文件丢失, 跳过
		}
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt > out[j].DeletedAt })
	return out
}

// restore 还原回收站条目; targetRel 为空时还原到原位置。
func (ts *trashStore) restore(u *UserConfig, id string, targetRel string) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	it, ok := ts.items[id]
	if !ok {
		return fmt.Errorf("回收站记录不存在")
	}
	src := filepath.Join(ts.storePath(id), it.Name)
	if _, err := os.Lstat(src); err != nil {
		return fmt.Errorf("回收站文件已丢失")
	}
	destDir := u.Root
	if targetRel != "" {
		d, err := resolveInRoot(u, targetRel)
		if err != nil {
			return err
		}
		destDir = d
	} else {
		parent := path.Dir(it.OrigPath)
		if d, err := resolveInRoot(u, parent); err == nil {
			destDir = d
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	dest := uniquePathIn(destDir, it.Name)
	if dest == "" {
		return fmt.Errorf("目标位置无法容纳该文件")
	}
	if err := os.Rename(src, dest); err != nil {
		return err
	}
	os.RemoveAll(ts.storePath(id))
	delete(ts.items, id)
	return ts.persistLocked()
}

func (ts *trashStore) deletePerm(id string) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if _, ok := ts.items[id]; !ok {
		return fmt.Errorf("回收站记录不存在")
	}
	os.RemoveAll(ts.storePath(id))
	delete(ts.items, id)
	return ts.persistLocked()
}

func (ts *trashStore) empty() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	n := 0
	for id := range ts.items {
		os.RemoveAll(ts.storePath(id))
		delete(ts.items, id)
		n++
	}
	if n > 0 {
		_ = ts.persistLocked()
	}
	return n
}

// cleanExpired 删除超过保留期的条目, 返回清理数量。
func (ts *trashStore) cleanExpired(retentionDays int) int {
	if retentionDays <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()
	ts.mu.Lock()
	var expired []string
	for id, it := range ts.items {
		if it.DeletedAt < cutoff {
			expired = append(expired, id)
		}
	}
	for _, id := range expired {
		os.RemoveAll(ts.storePath(id))
		delete(ts.items, id)
	}
	if len(expired) > 0 {
		_ = ts.persistLocked()
	}
	ts.mu.Unlock()
	return len(expired)
}

// ---------- HTTP handlers ----------

func (app *App) handleTrashList(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ts := app.Trash[u.Username]
	if ts == nil {
		writeErr(w, fmt.Errorf("回收站不可用"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": ts.list()})
}

func (app *App) handleTrashRestore(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ts := app.Trash[u.Username]
	if ts == nil {
		writeErr(w, fmt.Errorf("回收站不可用"))
		return
	}
	var req struct {
		ID   string `json:"id"`
		Path string `json:"path"` // 可选: 还原目标目录
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ID == "" {
		writeErr(w, fmt.Errorf("缺少 id"))
		return
	}
	if err := ts.restore(u, req.ID, req.Path); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (app *App) handleTrashDelete(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ts := app.Trash[u.Username]
	if ts == nil {
		writeErr(w, fmt.Errorf("回收站不可用"))
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := ts.deletePerm(req.ID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (app *App) handleTrashEmpty(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	ts := app.Trash[u.Username]
	if ts == nil {
		writeErr(w, fmt.Errorf("回收站不可用"))
		return
	}
	n := ts.empty()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": n})
}

// trashCleanLoop 每小时清理一次过期回收站条目。
func (app *App) trashCleanLoop() {
	app.cleanTrash()
	t := time.NewTicker(1 * time.Hour)
	defer t.Stop()
	for range t.C {
		app.cleanTrash()
	}
}

func (app *App) cleanTrash() {
	days := *app.Cfg.Trash.RetentionDays
	if days <= 0 {
		return
	}
	for name, ts := range app.Trash {
		if n := ts.cleanExpired(days); n > 0 {
			log.Printf("回收站: 用户 %s 清理了 %d 个超过 %d 天的条目", name, n, days)
		}
	}
}