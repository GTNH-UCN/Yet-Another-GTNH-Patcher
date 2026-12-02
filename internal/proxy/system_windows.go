//go:build windows

package proxy

import (
	"net/url"

	"golang.org/x/sys/windows/registry"
)

func readOSProxy(target *url.URL) (string, string) {
	key, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return "", ""
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return "", ""
	}

	rawServer, _, err := key.GetStringValue("ProxyServer")
	if err != nil || rawServer == "" {
		return "", ""
	}

	if target != nil {
		if override, _, oerr := key.GetStringValue("ProxyOverride"); oerr == nil {
			if IsBypassedByOverride(target.Hostname(), override) {
				return "", ""
			}
		}
	}

	scheme := "https"
	if target != nil && target.Scheme != "" {
		scheme = target.Scheme
	}
	parsed := ParseWindowsProxyServer(rawServer, scheme)
	if parsed == "" {
		return "", ""
	}
	return parsed, "Windows 系统代理"
}
