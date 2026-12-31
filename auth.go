package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const sessionCookie = "filebox_session"

const (
	maxLoginFails   = 10
	loginFailWindow = 5 * time.Minute
)

type sessionInfo struct {
	Username string
	Expires  time.Time
}

type rateState struct {
	count   int
	resetAt time.Time
}

type Auth struct {
	cfg      *Config
	users    map[string]*UserConfig
	mu       sync.Mutex
	sessions map[string]*sessionInfo
	rates    map[string]*rateState
}

func NewAuth(cfg *Config) *Auth {
	users := make(map[string]*UserConfig, len(cfg.Users))
	for i := range cfg.Users {
		users[cfg.Users[i].Username] = &cfg.Users[i]
	}
	a := &Auth{
		cfg:      cfg,
		users:    users,
		sessions: make(map[string]*sessionInfo),
		rates:    make(map[string]*rateState),
	}
	go a.cleanupLoop()
	return a
}

func (a *Auth) cleanupLoop() {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for range t.C {
		now := time.Now()
		a.mu.Lock()
		for k, s := range a.sessions {
			if now.After(s.Expires) {
				delete(a.sessions, k)
			}
		}
		for k, r := range a.rates {
			if now.After(r.resetAt) {
				delete(a.rates, k)
			}
		}
		a.mu.Unlock()
	}
}

func randomToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *Auth) allowLogin(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.rates[ip]
	if !ok || time.Now().After(r.resetAt) {
		return true
	}
	return r.count < maxLoginFails
}

func (a *Auth) recordFail(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	r, ok := a.rates[ip]
	if !ok || now.After(r.resetAt) {
		a.rates[ip] = &rateState{count: 1, resetAt: now.Add(loginFailWindow)}
		return
	}
	r.count++
}

func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := a.clientIP(r)
	if !a.allowLogin(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "失败次数过多，请 5 分钟后再试"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, ok := a.users[req.Username]
	if !ok || subtle.ConstantTimeCompare([]byte(u.Password), []byte(req.Password)) != 1 {
		a.recordFail(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "用户名或密码错误"})
		return
	}
	token := randomToken()
	ttl := time.Duration(*a.cfg.Server.SessionHours) * time.Hour
	a.mu.Lock()
	a.sessions[token] = &sessionInfo{Username: u.Username, Expires: time.Now().Add(ttl)}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   *a.cfg.Server.SecureCookie,
		MaxAge:   *a.cfg.Server.SessionHours * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": u.Username})
}

// clientIP 返回用于登录限流的客户端 IP。
// 默认取连接对端地址; 开启 trust_proxy 后取 X-Forwarded-For 的第一段(最接近客户端的)。
// 注意: trust_proxy 只有在服务置于可信反向代理之后、且后端端口不对外直接暴露时才安全,
// 否则客户端可伪造 XFF 头绕过限流。
func (a *Auth) clientIP(r *http.Request) string {
	if *a.cfg.Server.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if ip := net.ParseIP(first); ip != nil {
				return ip.String()
			}
		}
	}
	if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && ip != "" {
		return ip
	}
	return r.RemoteAddr
}

func (a *Auth) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *Auth) handleMe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "未登录"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": u.Username})
}

type userCtxKey struct{}

// Mw 校验会话 Cookie, 并把用户注入请求上下文。
func (a *Auth) Mw(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "未登录"})
			return
		}
		a.mu.Lock()
		s, ok := a.sessions[c.Value]
		a.mu.Unlock()
		if !ok || time.Now().After(s.Expires) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "登录已过期，请重新登录"})
			return
		}
		u, ok := a.users[s.Username]
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "用户不存在"})
			return
		}
		next(w, r.Clone(context.WithValue(r.Context(), userCtxKey{}, u)))
	}
}

func currentUser(r *http.Request) *UserConfig {
	u, _ := r.Context().Value(userCtxKey{}).(*UserConfig)
	return u
}
