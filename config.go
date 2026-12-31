package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config 全部配置来自配置文件, 没有内置管理员账户。
type Config struct {
	Server ServerConfig `yaml:"server"`
	Trash  TrashConfig  `yaml:"trash"`
	Index  IndexConfig  `yaml:"index"`
	Search SearchConfig `yaml:"search"`
	Upload UploadConfig `yaml:"upload"`
	Users  []UserConfig `yaml:"users"`
}

type ServerConfig struct {
	Port         *int `yaml:"port"`           // 默认 8080
	SessionHours *int `yaml:"session_hours"`  // 会话有效期(小时), 默认 72
	SecureCookie *bool `yaml:"secure_cookie"` // 设为 true 时会话 Cookie 带 Secure 标志(HTTPS 站点必开), 默认 false
	TrustProxy   *bool `yaml:"trust_proxy"`   // 设为 true 时从 X-Forwarded-For 取客户端 IP 做登录限流(仅在反向代理后且后端端口已隔离时开启), 默认 false
}

type TrashConfig struct {
	// 回收站保留天数; 0 表示永久保留(只手动清理), 负数同 0
	RetentionDays *int `yaml:"retention_days"`
}

type IndexConfig struct {
	Enabled      *bool `yaml:"enabled"`       // 文件索引, 默认关闭
	RebuildHours *int  `yaml:"rebuild_hours"` // 索引重建周期(小时), 默认 6
}

type SearchConfig struct {
	MaxScan        *int `yaml:"max_scan"`         // 无索引搜索最多扫描的条目数, 默认 200000
	MaxResults     *int `yaml:"max_results"`      // 最多返回结果数, 默认 1000
	TimeoutSeconds *int `yaml:"timeout_seconds"`  // 搜索超时(秒), 默认 10
}

type UploadConfig struct {
	MaxSizeMB *int `yaml:"max_size_mb"` // 单次上传请求大小上限(MB), 0 不限制
}

type UserConfig struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Root     string `yaml:"root"` // 加载后为绝对路径(已解析符号链接)
}

func LoadConfig(path string) (*Config, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("读取配置失败: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("解析配置失败: %w", err)
	}

	// 默认值
	defInt := func(p **int, v int) {
		if *p == nil {
			n := v
			*p = &n
		}
	}
	defBool := func(p **bool, v bool) {
		if *p == nil {
			b := v
			*p = &b
		}
	}
	defInt(&c.Server.Port, 8080)
	defInt(&c.Server.SessionHours, 72)
	defBool(&c.Server.SecureCookie, false)
	defBool(&c.Server.TrustProxy, false)
	defInt(&c.Trash.RetentionDays, 30)
	defBool(&c.Index.Enabled, false)
	defInt(&c.Index.RebuildHours, 6)
	defInt(&c.Search.MaxScan, 200000)
	defInt(&c.Search.MaxResults, 1000)
	defInt(&c.Search.TimeoutSeconds, 10)
	defInt(&c.Upload.MaxSizeMB, 0)

	if len(c.Users) == 0 {
		return nil, fmt.Errorf("配置中至少需要定义一个用户 (users)")
	}

	// 相对路径以配置文件所在目录为基准
	baseDir := filepath.Dir(absPath)
	seen := map[string]bool{}
	rootsSeen := map[string]bool{}
	for i := range c.Users {
		u := &c.Users[i]
		u.Username = strings.TrimSpace(u.Username)
		if u.Username == "" {
			return nil, fmt.Errorf("users[%d]: username 不能为空", i)
		}
		if seen[u.Username] {
			return nil, fmt.Errorf("用户名重复: %s", u.Username)
		}
		seen[u.Username] = true
		if u.Password == "" {
			return nil, fmt.Errorf("用户 %s: password 不能为空", u.Username)
		}
		if strings.TrimSpace(u.Root) == "" {
			return nil, fmt.Errorf("用户 %s: root 不能为空", u.Username)
		}
		root := u.Root
		if !filepath.IsAbs(root) {
			root = filepath.Join(baseDir, root)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return nil, fmt.Errorf("用户 %s: 无法创建目录 %s: %w", u.Username, root, err)
		}
		absRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			absRoot, _ = filepath.Abs(root)
		}
		if rootsSeen[absRoot] {
			// 允许多用户共享目录, 仅提示
			fmt.Printf("警告: 用户 %s 的 root 与其他用户相同 (%s)\n", u.Username, absRoot)
		}
		rootsSeen[absRoot] = true
		u.Root = absRoot
	}
	return &c, nil
}
