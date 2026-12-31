package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type searchHit struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

// handleSearch 索引开启时走内存索引, 否则并发扫描文件系统(带限流)。
func (app *App) handleSearch(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if q == "" {
		writeErr(w, fmt.Errorf("搜索关键词不能为空"))
		return
	}
	maxResults := *app.Cfg.Search.MaxResults

	if *app.Cfg.Index.Enabled {
		idx := app.Indexes[u.Username]
		start := time.Now()
		idx.ensureBuilt()
		hits := idx.search(q, maxResults)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "results": hits, "scanned": idx.count,
			"truncated": false, "indexed": true,
			"elapsedMs": time.Since(start).Milliseconds(),
		})
		return
	}

	start := time.Now()
	results, scanned, truncated := scanSearch(
		u, q, *app.Cfg.Search.MaxScan, maxResults, *app.Cfg.Search.TimeoutSeconds)
	sort.Slice(results, func(i, j int) bool { return results[i].Path < results[j].Path })
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "results": results, "scanned": scanned,
		"truncated": truncated, "indexed": false,
		"elapsedMs": time.Since(start).Milliseconds(),
	})
}

// scanSearch 用共享栈 + 多 worker 并发遍历目录树, 只匹配文件名,
// 命中后才读取大小/时间; 受 maxScan、maxResults、timeout 三重限制。
func scanSearch(u *UserConfig, qLower string, maxScan, maxResults, timeoutSec int) ([]searchHit, int64, bool) {
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var (
		scanned   int64
		mu        sync.Mutex
		hits      = make([]searchHit, 0, 64)
		truncated bool
		stackMu   sync.Mutex
		stack     = []string{u.Root}
		wg        sync.WaitGroup
	)

	workers := runtime.NumCPU() * 2
	if workers < 4 {
		workers = 4
	}
	if workers > 32 {
		workers = 32
	}

	stopAll := func() {
		mu.Lock()
		truncated = true
		mu.Unlock()
		cancel()
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				stackMu.Lock()
				if len(stack) == 0 {
					stackMu.Unlock()
					return
				}
				dir := stack[0]
				stack = stack[1:]
				stackMu.Unlock()

				ents, err := os.ReadDir(dir)
				if err != nil {
					continue
				}
				for _, e := range ents {
					select {
					case <-ctx.Done():
						return
					default:
					}
					name := e.Name()
					if name == trashDirName {
						continue
					}
					full := filepath.Join(dir, name)
					if atomic.AddInt64(&scanned, 1) > int64(maxScan) {
						stopAll()
						return
					}
					if e.IsDir() {
						stackMu.Lock()
						stack = append(stack, full)
						stackMu.Unlock()
						continue
					}
					if strings.Contains(strings.ToLower(name), qLower) {
						var size, mtime int64
						if fi, err := e.Info(); err == nil {
							size = fi.Size()
							mtime = fi.ModTime().Unix()
						}
						mu.Lock()
						hits = append(hits, searchHit{
							Path: absToRel(u, full), Name: name,
							Size: size, Mtime: mtime,
						})
						enough := len(hits) >= maxResults
						mu.Unlock()
						if enough {
							stopAll()
							return
						}
					}
				}
			}
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	return hits, scanned, truncated
}