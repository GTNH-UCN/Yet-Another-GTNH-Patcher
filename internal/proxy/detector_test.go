package proxy

import (
	"net/url"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"golang.org/x/net/http/httpproxy"
)

func TestParseWindowsProxyServer(t *testing.T) {
	cases := []struct {
		raw    string
		scheme string
		want   string
	}{
		{"127.0.0.1:7890", "https", "http://127.0.0.1:7890"},
		{"http://127.0.0.1:7890", "https", "http://127.0.0.1:7890"},
		{"http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892", "https", "http://127.0.0.1:7891"},
		{"socks=127.0.0.1:10808", "https", "socks5://127.0.0.1:10808"},
		{"", "https", ""},
	}
	for _, tc := range cases {
		got := ParseWindowsProxyServer(tc.raw, tc.scheme)
		if got != tc.want {
			t.Errorf("ParseWindowsProxyServer(%q, %q) = %q, want %q", tc.raw, tc.scheme, got, tc.want)
		}
	}
}

func TestSystemProxySnapshotRespectsEachTarget(t *testing.T) {
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(key, "")
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	t.Setenv("NO_PROXY", "raw.githubusercontent.com")
	// 使用明确的环境快照，Windows 机器上的个人注册表不应影响本测试。
	state := resolveSystemState(mustProxyURL(t, DefaultTargetURL), nil, "", httpproxy.FromEnvironment().ProxyFunc())
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	for _, tc := range []struct{ target, want string }{
		{"https://api.github.com", "http://127.0.0.1:7890"},
		{"https://raw.githubusercontent.com/owner/repo/file", ""},
		{"https://release-assets.githubusercontent.com/file", "http://127.0.0.1:7890"},
	} {
		got, err := state.ProxyForURL(mustProxyURL(t, tc.target))
		addr := ""
		if got != nil {
			addr = got.String()
		}
		if err != nil || addr != tc.want {
			t.Fatalf("%s: got=%s want=%s err=%v", tc.target, addr, tc.want, err)
		}
	}
}

func TestWindowsBypassDoesNotFallBackToEnvironment(t *testing.T) {
	envCalls := 0
	env := func(*url.URL) (*url.URL, error) { envCalls++; return mustProxyURL(t, "http://127.0.0.1:9999"), nil }
	state := resolveSystemState(mustProxyURL(t, DefaultTargetURL), windowsProxyResolver("https=127.0.0.1:7890", "api.github.com;raw.githubusercontent.com"), "Windows 系统代理", env)
	if state.UsingProxy {
		t.Fatal("API bypass not displayed")
	}
	for _, host := range []string{"api.github.com", "raw.githubusercontent.com", "github.com"} {
		got, err := state.ProxyForURL(mustProxyURL(t, "https://"+host))
		if err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (host != "github.com") {
			t.Fatalf("unexpected bypass for %s: %v", host, got)
		}
	}
	if envCalls != 0 {
		t.Fatal("explicit Windows bypass fell back to environment")
	}
}

func TestCustomProxyIgnoresSystemBypass(t *testing.T) {
	t.Setenv("NO_PROXY", "*")
	state := Resolve(config.ProxyModeCustom, "http://user:secret@127.0.0.1:7890")
	got, err := state.ProxyForURL(mustProxyURL(t, DefaultTargetURL))
	if err != nil || got == nil || got.Host != "127.0.0.1:7890" {
		t.Fatalf("custom proxy overridden: %v %v", got, err)
	}
}

func TestInvalidProxyErrorDoesNotExposeCredentials(t *testing.T) {
	for _, raw := range []string{"http://user:secret@127.0.0.1:badport", "http://user:secret%wrong@127.0.0.1:7890"} {
		_, err := NormalizeProxyURL(raw)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "user") {
			t.Fatalf("unsafe proxy error: %v", err)
		}
		state := Resolve(config.ProxyModeCustom, raw)
		if strings.Contains(state.Warning, "secret") {
			t.Fatal("warning leaked credentials")
		}
	}
}

func TestWindowsBypassIPv6(t *testing.T) {
	for _, host := range []string{"::1", "[::1]", "[::1]:8080"} {
		if !IsBypassedByOverride(host, "::1") {
			t.Errorf("IPv6 bypass failed: %s", host)
		}
	}
}

func mustProxyURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestIsBypassedByOverride(t *testing.T) {
	override := "localhost;127.*;*.internal.corp;<local>"
	if !IsBypassedByOverride("127.0.0.1:8080", override) {
		t.Fatal("expected 127.0.0.1 to match 127.*")
	}
	if !IsBypassedByOverride("intranet", override) {
		t.Fatal("expected intranet to match <local>")
	}
	if !IsBypassedByOverride("git.internal.corp", override) {
		t.Fatal("expected git.internal.corp to match *.internal.corp")
	}
	if IsBypassedByOverride("api.github.com", override) {
		t.Fatal("did not expect api.github.com to be bypassed")
	}
}

func TestResolveModesAndCredentialRedaction(t *testing.T) {
	direct := Resolve(config.ProxyModeDirect, "")
	if direct.UsingProxy {
		t.Fatal("expected direct mode to have UsingProxy=false")
	}

	custom := Resolve(config.ProxyModeCustom, "http://user:secret@127.0.0.1:7890")
	if !custom.UsingProxy {
		t.Fatal("expected valid custom proxy to have UsingProxy=true")
	}
	if got := custom.DisplayAddr(); got != "***@127.0.0.1:7890" {
		t.Fatalf("DisplayAddr leaked credentials or wrong format: got %q", got)
	}
}
