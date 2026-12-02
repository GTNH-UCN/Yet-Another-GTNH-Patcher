//go:build windows

package proxy

import (
	"net/url"

	"golang.org/x/sys/windows/registry"
)

func readOSProxy() (func(*url.URL) (*url.URL, error), string) {
	key, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return nil, ""
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return nil, ""
	}

	rawServer, _, err := key.GetStringValue("ProxyServer")
	if err != nil || rawServer == "" {
		return nil, ""
	}

	override, _, _ := key.GetStringValue("ProxyOverride")
	return windowsProxyResolver(rawServer, override), "Windows 系统代理"
}
