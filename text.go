package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// maxTextSize 在线查看/编辑的文本大小上限(2MB)。
const maxTextSize = 2 * 1024 * 1024

// textExts 允许在线查看/编辑的文件扩展名。
var textExts = map[string]bool{
	".txt": true, ".log": true, ".md": true, ".markdown": true,
	".json": true, ".csv": true, ".tsv": true, ".yml": true, ".yaml": true,
	".xml": true, ".ini": true, ".conf": true, ".cfg": true, ".env": true,
	".js": true, ".ts": true, ".css": true, ".html": true, ".htm": true,
	".py": true, ".sh": true, ".go": true, ".java": true, ".c": true,
	".cpp": true, ".h": true, ".sql": true,
	".gitignore": true, ".dockerignore": true,
}

func isTextFile(name string) bool {
	return textExts[strings.ToLower(filepath.Ext(name))]
}

// handleTextGet 读取文本文件内容(在线查看/编辑)。
func (app *App) handleTextGet(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	abs, err := resolveInRoot(u, r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		writeErr(w, fmt.Errorf("文件不存在"))
		return
	}
	if !isTextFile(abs) {
		writeErr(w, fmt.Errorf("仅支持文本文件在线查看"))
		return
	}
	if fi.Size() > maxTextSize {
		writeErr(w, fmt.Errorf("文件超过 2MB, 请下载后查看"))
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		writeErr(w, err)
		return
	}
	content := strings.TrimPrefix(string(data), "\ufeff")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "content": content, "size": fi.Size(),
	})
}

// handleTextSave 保存文本文件(新建或覆盖), 先写临时文件再原子改名。
// create_only=true 时若文件已存在则报错, 用于"新建文本"避免覆盖。
func (app *App) handleTextSave(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		CreateOnly bool   `json:"create_only"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	abs, err := resolveInRoot(u, req.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	if fi, err := os.Stat(abs); err == nil {
		if fi.IsDir() {
			writeErr(w, fmt.Errorf("目标是一个目录"))
			return
		}
		if req.CreateOnly {
			writeErr(w, fmt.Errorf("文件已存在, 请换个名称或直接打开编辑"))
			return
		}
	}
	if !isTextFile(abs) {
		writeErr(w, fmt.Errorf("仅支持保存文本文件类型"))
		return
	}
	if len(req.Content) > maxTextSize {
		writeErr(w, fmt.Errorf("内容超过 2MB 上限"))
		return
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		writeErr(w, err)
		return
	}
	tmp := abs + ".filebox_save_tmp_" + randomToken()
	if err := os.WriteFile(tmp, []byte(req.Content), 0o644); err != nil {
		writeErr(w, err)
		return
	}
	// 覆盖已有文件时保留原权限
	if fi, err := os.Stat(abs); err == nil {
		_ = os.Chmod(tmp, fi.Mode().Perm())
	}
	if err := os.Rename(tmp, abs); err != nil {
		os.Remove(tmp)
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}