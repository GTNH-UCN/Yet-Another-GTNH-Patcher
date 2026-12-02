package proxy

import (
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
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
