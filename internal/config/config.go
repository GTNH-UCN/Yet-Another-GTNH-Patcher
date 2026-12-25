package config

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ProxyMode 定义网络连接代理策略。
type ProxyMode string

const (
	ProxyModeSystem ProxyMode = "system" // 默认跟随系统代理（Windows 注册表 Internet Settings / 环境变量）
	ProxyModeCustom ProxyMode = "custom" // 使用用户在软件内指定的代理地址
	ProxyModeDirect ProxyMode = "direct" // 强制直连（不使用代理）
)

const (
	DefaultAppRepo         = "GTNH-UCN/Yet-Another-GTNH-Patcher"
	DefaultTranslationRepo = "GTNH-UCN/Translation-of-GTNH"
	DefaultModPatchRepo    = "GTNH-UCN/GTNH2026-Patch"
	DefaultDownloadThreads = 8
	MaxDownloadThreads     = 32
	MaxRecentDirs          = 8
)

// Config 保存用户的本地偏好配置（UTF-8 JSON）。
type Config struct {
	GameDir         string    `json:"game_dir"`
	RecentGameDirs  []string  `json:"recent_game_dirs,omitempty"`
	ProxyMode       ProxyMode `json:"proxy_mode"`
	CustomProxyURL  string    `json:"custom_proxy_url,omitempty"`
	DownloadThreads int       `json:"download_threads"`
	AppRepo         string    `json:"app_repo"`
	TranslationRepo string    `json:"translation_repo"`
	ModPatchRepo    string    `json:"mod_patch_repo"`
	ExcludeRootDocs bool      `json:"exclude_root_docs"`
}

// Default 返回带合理默认值的初始配置。
// 若检测到旧版 PatchUpdater 遗留的 GTNHDir 环境变量且当前未配置目录，会自动预填供后续合法性校验。
func Default() Config {
	legacyDir := strings.TrimSpace(os.Getenv("GTNHDir"))
	return Config{
		GameDir:         legacyDir,
		ProxyMode:       ProxyModeSystem,
		DownloadThreads: DefaultDownloadThreads,
		AppRepo:         DefaultAppRepo,
		TranslationRepo: DefaultTranslationRepo,
		ModPatchRepo:    DefaultModPatchRepo,
		ExcludeRootDocs: true,
	}
}

// DefaultPath 返回当前操作系统标准用户配置目录下的配置文件路径。
func DefaultPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", errors.New("无法定位用户配置目录")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "yagp", "config.json"), nil
}

// Load 从指定路径加载配置；若文件不存在则返回默认配置。
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}

	// 在 Default 基础上反序列化，保留缺省布尔值与默认仓库配置
	if jsontext.Value(data).Kind() != '{' || !jsontext.Value(data).IsValid() {
		return Config{}, errors.New("配置必须是有效的 UTF-8 JSON 对象，且字段不能重复")
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default(), err
	}
	cfg.Normalize()
	if err := cfg.validateRepositories(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Save 先写入同目录临时文件，再重命名替换偏好配置，内容为可读缩进的 UTF-8 JSON。
func (c *Config) Save(path string) error {
	c.Normalize()
	if err := c.validateRepositories(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	// 偏好中可能包含代理凭据，不能复用上次残留的文件或跟随其链接。
	tmp, err := os.CreateTemp(filepath.Dir(path), ".yagp-config-*")
	if err != nil {
		return err
	}
	_, writeErr := tmp.Write(data)
	err = errors.Join(writeErr, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

// NormalizeRepository 校验并规整 GitHub 的 owner/repo 标识；allowEmpty 表示允许停用该来源。
// 不把完整 URL 当成仓库标识，避免错误配置在请求阶段被误报为仓库未发布。
func NormalizeRepository(raw string, allowEmpty bool) (string, error) {
	repo := strings.Trim(strings.TrimSpace(raw), "/")
	if repo == "" && allowEmpty {
		return "", nil
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || parts[1] == "." || parts[1] == ".." {
		return "", errors.New("仓库地址须为 owner/repo 格式，不能填写完整 URL")
	}
	for i, part := range parts {
		for _, c := range part {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || i == 1 && (c == '_' || c == '.') {
				continue
			}
			return "", errors.New("仓库地址须为 owner/repo 格式，不能包含空格、查询参数或完整 URL")
		}
	}
	return repo, nil
}

func (c *Config) validateRepositories() error {
	for _, field := range []struct {
		name       string
		value      *string
		allowEmpty bool
	}{
		{"app_repo", &c.AppRepo, false},
		{"translation_repo", &c.TranslationRepo, false},
		{"mod_patch_repo", &c.ModPatchRepo, true},
	} {
		value, err := NormalizeRepository(*field.value, field.allowEmpty)
		if err != nil {
			return fmt.Errorf("配置 %s 无效: %w", field.name, err)
		}
		*field.value = value
	}
	return nil
}

// Normalize 规整配置项并补齐空缺默认值。
func (c *Config) Normalize() {
	switch c.ProxyMode {
	case ProxyModeSystem, ProxyModeCustom, ProxyModeDirect:
	default:
		c.ProxyMode = ProxyModeSystem
	}
	c.GameDir = strings.TrimSpace(c.GameDir)
	c.CustomProxyURL = strings.TrimSpace(c.CustomProxyURL)
	if c.DownloadThreads <= 0 {
		c.DownloadThreads = DefaultDownloadThreads
	} else if c.DownloadThreads > MaxDownloadThreads {
		c.DownloadThreads = MaxDownloadThreads
	}
	if strings.TrimSpace(c.AppRepo) == "" {
		c.AppRepo = DefaultAppRepo
	}
	if strings.TrimSpace(c.TranslationRepo) == "" {
		c.TranslationRepo = DefaultTranslationRepo
	}
}

// SetGameDir 更新当前游戏目录并维护去重后的最近目录列表。
func (c *Config) SetGameDir(dir string) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	c.GameDir = clean
	if clean == "" || clean == "." {
		return
	}

	next := make([]string, 0, MaxRecentDirs)
	next = append(next, clean)
	for _, existing := range c.RecentGameDirs {
		existingClean := filepath.Clean(strings.TrimSpace(existing))
		if existingClean == "" || existingClean == "." || equalPath(existingClean, clean) {
			continue
		}
		next = append(next, existingClean)
		if len(next) >= MaxRecentDirs {
			break
		}
	}
	c.RecentGameDirs = next
}

func equalPath(a, b string) bool {
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}
