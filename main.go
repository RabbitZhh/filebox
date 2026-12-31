package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

//go:embed web
var webFS embed.FS

// App 持有全局状态, 各 handler 通过闭包访问。
type App struct {
	Cfg     *Config
	Auth    *Auth
	Trash   map[string]*trashStore
	Indexes map[string]*fileIndex
}

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	flag.Parse()

	cfg, err := LoadConfig(*configPath)
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}

	app := &App{
		Cfg:     cfg,
		Auth:    NewAuth(cfg),
		Trash:   make(map[string]*trashStore),
		Indexes: make(map[string]*fileIndex),
	}
	for i := range cfg.Users {
		u := &cfg.Users[i]
		ts, err := loadTrashStore(u)
		if err != nil {
			log.Printf("警告: 用户 %s 回收站初始化失败: %v", u.Username, err)
		} else {
			app.Trash[u.Username] = ts
		}
		app.Indexes[u.Username] = newFileIndex(u)
	}

	if *cfg.Index.Enabled {
		log.Println("索引: 已开启, 首次搜索时懒加载构建")
		go app.rebuildIndexLoop()
	}
	if *cfg.Trash.RetentionDays > 0 {
		go app.trashCleanLoop()
	}

	mux := http.NewServeMux()
	webRoot, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(webRoot)))

	// 无需登录
	// 注意: /api/me 必须包 Mw, 否则已登录用户拿不到上下文用户, 刷新页面会退回登录页
	mux.HandleFunc("GET /api/me", app.Auth.Mw(app.Auth.handleMe))
	mux.HandleFunc("POST /api/login", app.Auth.handleLogin)
	mux.HandleFunc("POST /api/logout", app.Auth.handleLogout)

	// 需要登录
	mux.HandleFunc("GET /api/list", app.Auth.Mw(app.handleList))
	mux.HandleFunc("POST /api/mkdir", app.Auth.Mw(app.handleMkdir))
	mux.HandleFunc("POST /api/rename", app.Auth.Mw(app.handleRename))
	mux.HandleFunc("POST /api/delete", app.Auth.Mw(app.handleDelete))
	mux.HandleFunc("POST /api/upload", app.Auth.Mw(app.handleUpload))
	mux.HandleFunc("GET /api/download", app.Auth.Mw(app.handleDownload))
	mux.HandleFunc("GET /api/text", app.Auth.Mw(app.handleTextGet))
	mux.HandleFunc("POST /api/text", app.Auth.Mw(app.handleTextSave))
	mux.HandleFunc("GET /api/search", app.Auth.Mw(app.handleSearch))
	mux.HandleFunc("GET /api/trash", app.Auth.Mw(app.handleTrashList))
	mux.HandleFunc("POST /api/trash/restore", app.Auth.Mw(app.handleTrashRestore))
	mux.HandleFunc("POST /api/trash/delete", app.Auth.Mw(app.handleTrashDelete))
	mux.HandleFunc("POST /api/trash/empty", app.Auth.Mw(app.handleTrashEmpty))

	addr := fmt.Sprintf(":%d", *cfg.Server.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           withSecurityHeaders(withOriginCheck(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	go func() {
		log.Printf("Filebox 已启动: http://0.0.0.0%s  (%d 个用户, 索引: %v, 回收站保留: %d 天)",
			addr, len(cfg.Users), *cfg.Index.Enabled, *cfg.Trash.RetentionDays)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Println("正在关闭...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// ---------- 通用辅助 ----------

// withOriginCheck 状态改变请求(非 GET/HEAD/OPTIONS)若携带 Origin 头, 必须与 Host 一致,
// 否则拒绝。作为 SameSite=Lax 之外的第二道 CSRF 防线; 不带 Origin 的请求(脚本/老浏览器)放行。
func withOriginCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "跨站请求被拒绝"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// withSecurityHeaders 为所有响应补充基础安全头。
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

// decodeJSON 解析请求体 JSON, 失败时已写入错误响应并返回 false。
// 上限 16MB: 文本保存接口内容上限 2MB, JSON 转义后可能膨胀数倍。
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(v); err != nil {
		writeErr(w, fmt.Errorf("请求格式错误"))
		return false
	}
	return true
}
