package proxy

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"golang.org/x/net/http/httpproxy"
)

const DefaultTargetURL = "https://api.github.com"

// State 表示当前生效的网络代理状态，供 HTTP 客户端与 TUI 状态栏使用。
type State struct {
	Mode       config.ProxyMode
	UsingProxy bool   // 当前实际是否走代理；为 false 时界面须以红色高亮提示直连状态
	ProxyURL   string // 完整代理 URL（含协议头），直连时为空
	Source     string // 来源描述（如 "Windows 系统代理"、"系统环境变量"、"手动配置"、"直连"）
	Warning    string // 异常或直连风险说明
}

// DisplayAddr 返回脱敏后的代理显示地址（隐藏用户名密码），直连时返回空字符串。
func (s State) DisplayAddr() string {
	if !s.UsingProxy || s.ProxyURL == "" {
		return ""
	}
	u, err := url.Parse(s.ProxyURL)
	if err != nil {
		return s.ProxyURL
	}
	host := u.Host
	if u.User != nil {
		host = "***@" + host
	}
	if u.Scheme != "" && u.Scheme != "http" {
		return fmt.Sprintf("%s://%s", u.Scheme, host)
	}
	return host
}

// Resolve 根据配置模式解析目标 URL 对应的实际代理状态。
func Resolve(mode config.ProxyMode, customURL string) State {
	target, _ := url.Parse(DefaultTargetURL)

	switch mode {
	case config.ProxyModeDirect:
		return State{
			Mode:       config.ProxyModeDirect,
			UsingProxy: false,
			Source:     "手动强制直连",
			Warning:    "当前处于直连模式，国内网络访问 GitHub 可能缓慢或连接超时",
		}

	case config.ProxyModeCustom:
		normalized, err := NormalizeProxyURL(customURL)
		if err != nil {
			return State{
				Mode:       config.ProxyModeCustom,
				UsingProxy: false,
				Source:     "手动代理无效（已回退直连）",
				Warning:    fmt.Sprintf("自定义代理地址无效 (%v)，当前未走代理", err),
			}
		}
		return State{
			Mode:       config.ProxyModeCustom,
			UsingProxy: true,
			ProxyURL:   normalized,
			Source:     "手动配置代理",
		}

	default:
		// 默认：优先读取操作系统级代理（Windows 注册表 Internet Settings），再读取环境变量
		if winProxy, src := readOSProxy(target); winProxy != "" {
			if normalized, err := NormalizeProxyURL(winProxy); err == nil {
				return State{
					Mode:       config.ProxyModeSystem,
					UsingProxy: true,
					ProxyURL:   normalized,
					Source:     src,
				}
			}
		}

		envProxyFunc := httpproxy.FromEnvironment().ProxyFunc()
		if envURL, err := envProxyFunc(target); err == nil && envURL != nil && envURL.String() != "" {
			normalized, nerr := NormalizeProxyURL(envURL.String())
			if nerr == nil {
				return State{
					Mode:       config.ProxyModeSystem,
					UsingProxy: true,
					ProxyURL:   normalized,
					Source:     "系统环境变量代理",
				}
			}
		}

		return State{
			Mode:       config.ProxyModeSystem,
			UsingProxy: false,
			Source:     "未检测到系统代理",
			Warning:    "未检测到系统代理，当前使用直连连接 GitHub",
		}
	}
}

// NormalizeProxyURL 规整并校验用户或系统提供的代理地址，缺省协议头时补全 http://。
func NormalizeProxyURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("代理地址为空")
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("不支持的代理协议 %q（支持 http/https/socks5）", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("缺少代理主机或端口")
	}
	return u.String(), nil
}

// ParseWindowsProxyServer 解析 Windows Internet Settings 中的 ProxyServer 字符串。
// 支持单地址格式（"127.0.0.1:7890" / "http://127.0.0.1:7890"）
// 与多协议键值对格式（"http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891"）。
func ParseWindowsProxyServer(raw, targetScheme string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	targetScheme = strings.ToLower(strings.TrimSpace(targetScheme))
	if targetScheme == "" {
		targetScheme = "https"
	}

	if !strings.Contains(s, "=") {
		if normalized, err := NormalizeProxyURL(s); err == nil {
			return normalized
		}
		return ""
	}

	entries := make(map[string]string)
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		if k != "" && v != "" {
			entries[k] = v
		}
	}

	// 按 https -> http -> socks 优先级匹配目标协议
	candidates := []struct {
		key           string
		defaultScheme string
	}{
		{targetScheme, "http"},
		{"https", "http"},
		{"http", "http"},
		{"socks", "socks5"},
		{"socks5", "socks5"},
	}

	for _, c := range candidates {
		if val, ok := entries[c.key]; ok {
			if !strings.Contains(val, "://") {
				val = c.defaultScheme + "://" + val
			}
			if normalized, err := NormalizeProxyURL(val); err == nil {
				return normalized
			}
		}
	}
	return ""
}

// IsBypassedByOverride 判断目标主机是否命中 Windows ProxyOverride 绕过规则（如 "localhost;127.*;*.local"）。
func IsBypassedByOverride(host, proxyOverride string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || strings.TrimSpace(proxyOverride) == "" {
		return false
	}
	if idx := strings.IndexByte(host, ':'); idx >= 0 {
		host = host[:idx]
	}

	for _, pattern := range strings.Split(proxyOverride, ";") {
		p := strings.ToLower(strings.TrimSpace(pattern))
		if p == "" {
			continue
		}
		if p == "<local>" && !strings.Contains(host, ".") {
			return true
		}
		if matchWildcard(p, host) {
			return true
		}
	}
	return false
}

func matchWildcard(pattern, target string) bool {
	if pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == target
	}
	if !strings.HasPrefix(target, parts[0]) {
		return false
	}
	target = target[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		idx := strings.Index(target, parts[i])
		if idx < 0 {
			return false
		}
		target = target[idx+len(parts[i]):]
	}
	return strings.HasSuffix(target, parts[len(parts)-1])
}
