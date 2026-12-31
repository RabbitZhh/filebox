package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const trashDirName = ".trash"

// listEntry 列表接口返回的单个条目。
type listEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"` // Unix 秒
}

// resolveInRoot 把客户端传入的相对路径解析为用户目录内的绝对路径,
// 防止路径穿越 (../) 和访问回收站目录。
func resolveInRoot(u *UserConfig, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	rel = filepath.ToSlash(rel)
	if rel == "" {
		return u.Root, nil
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}
	clean := path.Clean(rel)
	if clean == "/" {
		return u.Root, nil
	}
	if clean == "/"+trashDirName || strings.HasPrefix(clean, "/"+trashDirName+"/") {
		return "", fmt.Errorf("禁止访问回收站目录")
	}
	joined := filepath.Join(u.Root, filepath.FromSlash(clean))
	abs, err := filepath.EvalSymlinks(joined)
	if err != nil {
		// 目标可能尚不存在(新建/上传场景), 解析其父目录
		parent := filepath.Dir(joined)
		if rp, err2 := filepath.EvalSymlinks(parent); err2 == nil {
			abs = filepath.Join(rp, filepath.Base(joined))
		} else {
			abs = joined
		}
	}
	if abs != u.Root && !strings.HasPrefix(abs, u.Root+string(os.PathSeparator)) {
		return "", fmt.Errorf("非法路径")
	}
	return abs, nil
}

// absToRel 把绝对路径转回客户端可见的相对路径(以 / 开头)。
func absToRel(u *UserConfig, abs string) string {
	rel, err := filepath.Rel(u.Root, abs)
	if err != nil || rel == "." {
		return "/"
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "/"
	}
	return "/" + filepath.ToSlash(rel)
}

func sanitizeFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\x00", "")
	if name == "" || name == "." || name == ".." || name == trashDirName {
		return ""
	}
	return name
}

// uniquePathIn 若目标已存在, 追加 " (1)"、" (2)" 后缀避免覆盖。
func uniquePathIn(dir, name string) string {
	cand := filepath.Join(dir, name)
	if _, err := os.Lstat(cand); os.IsNotExist(err) {
		return cand
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i <= 9999; i++ {
		cand = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return ""
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// handleList 分页列出目录内容(按需读取, 不建索引)。
func (app *App) handleList(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	q := r.URL.Query()

	dir, err := resolveInRoot(u, q.Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		writeErr(w, fmt.Errorf("目录不存在"))
		return
	}

	page := atoiDefault(q.Get("page"), 1)
	pageSize := atoiDefault(q.Get("pageSize"), 200)
	if pageSize < 1 {
		pageSize = 1
	}
	if pageSize > 1000 {
		pageSize = 1000
	}
	if page < 1 {
		page = 1
	}
	sortField := q.Get("sort")
	if sortField == "" {
		sortField = "name"
	}
	order := q.Get("order")
	if order != "desc" {
		order = "asc"
	}

	ents, err := os.ReadDir(dir)
	if err != nil {
		writeErr(w, err)
		return
	}
	entries := make([]listEntry, 0, len(ents))
	for _, e := range ents {
		if e.Name() == trashDirName {
			continue
		}
		le := listEntry{Name: e.Name(), IsDir: e.IsDir()}
		if fi, err := e.Info(); err == nil {
			le.Size = fi.Size()
			le.Mtime = fi.ModTime().Unix()
		}
		entries = append(entries, le)
	}

	less := func(a, b listEntry) bool {
		switch sortField {
		case "size":
			return a.Size < b.Size
		case "mtime":
			return a.Mtime < b.Mtime
		default:
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir // 目录永远在前
		}
		if order == "desc" {
			return less(b, a)
		}
		return less(a, b)
	})

	total := len(entries)
	pages := (total + pageSize - 1) / pageSize
	if pages == 0 {
		pages = 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if end > total {
		end = total
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"path":     absToRel(u, dir),
		"entries":  entries[start:end],
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
		"pages":    pages,
	})
}

// handleMkdir 新建目录。
func (app *App) handleMkdir(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	abs, err := resolveInRoot(u, req.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleRename 改名/移动(同一用户目录内), from 和 to 均为相对路径。
func (app *App) handleRename(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	fromAbs, err := resolveInRoot(u, req.From)
	if err != nil {
		writeErr(w, err)
		return
	}
	if fromAbs == u.Root || filepath.Base(fromAbs) == trashDirName {
		writeErr(w, fmt.Errorf("不能操作根目录或回收站"))
		return
	}
	if _, err := os.Lstat(fromAbs); err != nil {
		writeErr(w, fmt.Errorf("源文件不存在"))
		return
	}
	toAbs, err := resolveInRoot(u, req.To)
	if err != nil {
		writeErr(w, err)
		return
	}
	if filepath.Base(toAbs) == trashDirName {
		writeErr(w, fmt.Errorf("不能移动到回收站目录"))
		return
	}
	if _, err := os.Lstat(toAbs); err == nil {
		writeErr(w, fmt.Errorf("目标位置已存在同名文件"))
		return
	}
	if err := os.MkdirAll(filepath.Dir(toAbs), 0o755); err != nil {
		writeErr(w, err)
		return
	}
	if err := os.Rename(fromAbs, toAbs); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleDelete 删除(移入回收站)。
func (app *App) handleDelete(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Paths []string `json:"paths"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 {
		writeErr(w, fmt.Errorf("未指定要删除的路径"))
		return
	}
	ts := app.Trash[u.Username]
	if ts == nil {
		writeErr(w, fmt.Errorf("回收站不可用"))
		return
	}
	type itemResult struct {
		Path  string `json:"path"`
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	results := make([]itemResult, 0, len(req.Paths))
	allOK := true
	for _, p := range req.Paths {
		abs, err := resolveInRoot(u, p)
		if err != nil {
			results = append(results, itemResult{Path: p, Error: err.Error()})
			allOK = false
			continue
		}
		if abs == u.Root {
			results = append(results, itemResult{Path: p, Error: "不能删除根目录"})
			allOK = false
			continue
		}
		if _, err := ts.addToTrash(u, abs); err != nil {
			results = append(results, itemResult{Path: p, Error: err.Error()})
			allOK = false
			continue
		}
		results = append(results, itemResult{Path: p, OK: true})
	}
	status := http.StatusOK
	if !allOK {
		status = http.StatusMultiStatus
	}
	writeJSON(w, status, map[string]any{"ok": allOK, "results": results})
}

// sanitizeRelPath 校验上传用的相对路径(可含子目录), 拒绝路径穿越与回收站目录。
func sanitizeRelPath(rel string) (string, error) {
	rel = strings.ReplaceAll(rel, "\\", "/")
	for strings.HasPrefix(rel, "./") {
		rel = rel[2:]
	}
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return "", fmt.Errorf("空路径")
	}
	parts := strings.Split(rel, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." {
			return "", fmt.Errorf("非法路径段")
		}
		if p == trashDirName {
			return "", fmt.Errorf("禁止上传到回收站目录")
		}
		clean = append(clean, p)
	}
	return strings.Join(clean, "/"), nil
}

// uploadDest 计算上传的目标目录与最终文件名; rel 为客户端提供的相对路径(可含子目录)。
func uploadDest(targetDir, filename, rel string) (string, string, error) {
	if rel != "" {
		clean, err := sanitizeRelPath(rel)
		if err != nil {
			return "", "", err
		}
		base := sanitizeFilename(path.Base(clean))
		if base == "" {
			return "", "", fmt.Errorf("非法文件名")
		}
		return filepath.Join(targetDir, filepath.FromSlash(path.Dir(clean))), base, nil
	}
	base := sanitizeFilename(filename)
	if base == "" {
		return "", "", fmt.Errorf("非法文件名")
	}
	return targetDir, base, nil
}

// handleUpload 多文件上传到指定目录。
// 可选 relpaths 字段(与 files 按顺序一一对应)携带相对路径(可含子目录), 用于文件夹上传。
func (app *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if maxMB := *app.Cfg.Upload.MaxSizeMB; maxMB > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, int64(maxMB)*1024*1024)
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, fmt.Errorf("上传解析失败(可能超过大小限制): %v", err))
		return
	}
	targetDir, err := resolveInRoot(u, r.FormValue("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if info, err := os.Stat(targetDir); err != nil || !info.IsDir() {
		writeErr(w, fmt.Errorf("目标目录不存在"))
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		writeErr(w, fmt.Errorf("未收到文件"))
		return
	}
	if len(files) > 10000 {
		writeErr(w, fmt.Errorf("单次上传文件数超过上限(10000)"))
		return
	}
	relpaths := r.MultipartForm.Value["relpaths"]
	saved := make([]string, 0, len(files))
	var lastErr error
	for i, fh := range files {
		rel := ""
		if i < len(relpaths) {
			rel = strings.TrimSpace(relpaths[i])
		}
		destDir, baseName, err := uploadDest(targetDir, fh.Filename, rel)
		if err != nil {
			lastErr = err
			continue
		}
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			lastErr = err
			continue
		}
		// 防止目录中已有的符号链接把写入引出用户目录
		if rp, err := filepath.EvalSymlinks(destDir); err != nil ||
			(rp != u.Root && !strings.HasPrefix(rp, u.Root+string(os.PathSeparator))) {
			lastErr = fmt.Errorf("非法路径")
			continue
		}
		src, err := fh.Open()
		if err != nil {
			lastErr = err
			continue
		}
		dest := uniquePathIn(destDir, baseName)
		if dest == "" {
			src.Close()
			lastErr = fmt.Errorf("文件名 %s 无法找到可用名称", baseName)
			continue
		}
		tmp := filepath.Join(destDir, ".filebox_upload_"+randomToken()+".tmp")
		out, err := os.Create(tmp)
		if err != nil {
			src.Close()
			lastErr = err
			continue
		}
		_, copyErr := io.Copy(out, src)
		out.Close()
		src.Close()
		if copyErr != nil {
			os.Remove(tmp)
			lastErr = copyErr
			continue
		}
		if err := os.Rename(tmp, dest); err != nil {
			os.Remove(tmp)
			lastErr = err
			continue
		}
		if relSaved, err := filepath.Rel(targetDir, dest); err == nil {
			saved = append(saved, filepath.ToSlash(relSaved))
		} else {
			saved = append(saved, baseName)
		}
	}
	if len(saved) == 0 {
		writeErr(w, fmt.Errorf("上传失败: %v", lastErr))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": saved, "warning": lastErr})
}

// handleDownload 下载文件(支持 Range 断点续传)。
// dangerousExt 中的类型强制以附件下载, 防止上传的 HTML/SVG 等同源内联执行脚本。
var dangerousExt = map[string]bool{
	".html": true, ".htm": true, ".xhtml": true, ".shtml": true,
	".svg": true, ".xml": true, ".xht": true,
}

func (app *App) handleDownload(w http.ResponseWriter, r *http.Request) {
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
	disposition := "inline"
	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}
	if dangerousExt[strings.ToLower(filepath.Ext(fi.Name()))] {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("%s; filename*=UTF-8''%s", disposition, url.PathEscape(fi.Name())))
	http.ServeFile(w, r, abs)
}
