package version

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRepositoryVersionJSONValid(t *testing.T) {
	p := filepath.Join("..", "..", "version.json")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取仓库根目录 version.json 失败: %v", err)
	}
	var m RemoteManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("反序列化 version.json 失败: %v", err)
	}
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("仓库根目录 version.json 校验不通过: %v", err)
	}
}

func TestSemVerPrereleaseOrdering(t *testing.T) {
	sequence := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0-rc.2", "1.0.0-rc.10", "1.0.0"}
	for i := 0; i < len(sequence)-1; i++ {
		a, err := ParseSemVer(sequence[i])
		if err != nil {
			t.Fatal(err)
		}
		b, err := ParseSemVer(sequence[i+1])
		if err != nil {
			t.Fatal(err)
		}
		if a.Compare(b) >= 0 || b.Compare(a) <= 0 {
			t.Fatalf("incorrect order: %s / %s", a, b)
		}
	}
	m := RemoteManifest{LatestVersion: "1.0.0-rc.10", PromptVersion: "1.0.0-rc.10", ForceVersion: "1.0.0-rc.10"}
	res, err := Evaluate("1.0.0-rc.2", m)
	if err != nil || res.Level != UpdateForce {
		t.Fatalf("lost forced prerelease upgrade: %+v %v", res, err)
	}
	a, _ := ParseSemVer("v1.0.0+build.001")
	b, _ := ParseSemVer("V1.0.0+another")
	if a.Compare(b) != 0 {
		t.Fatal("build metadata affects priority")
	}
	big, _ := ParseSemVer("1.0.0-99999999999999999999999")
	small, _ := ParseSemVer("1.0.0-9999999999999999999999")
	if big.Compare(small) <= 0 {
		t.Fatal("numeric identifier overflow")
	}
}

func TestSemVerRejectsMalformedIdentifiers(t *testing.T) {
	for _, raw := range []string{"01.0.0", "1.0.0-01", "1.0.0-rc..1", "1.0.0-rc_1", "1.0.0+", "1.0.0+bad..meta"} {
		if _, err := ParseSemVer(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestReleaseURLAllowsOnlyWebPages(t *testing.T) {
	for _, raw := range []string{"https://github.com/o/r/releases", "http://example.com/page?q=x#download"} {
		if err := ValidateReleaseURL(raw); err != nil {
			t.Errorf("rejected %s: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "file:///tmp/run", `\\server\share\run.exe`, "custom:run", "https:///no-host", "https://:80/", "https://user:secret@example.com", "--help"} {
		if err := ValidateReleaseURL(raw); err == nil {
			t.Errorf("accepted unsafe URL %q", raw)
		}
	}
	m := RemoteManifest{LatestVersion: "1.0.0", PromptVersion: "1.0.0", ForceVersion: "1.0.0", ReleaseURL: "file:///tmp/run"}
	if err := ValidateManifest(m); err == nil {
		t.Fatal("manifest bypassed URL validation")
	}
	m.ReleaseURL = ""
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("empty defaultable URL rejected: %v", err)
	}
}

func TestParseAndCompareSemVer(t *testing.T) {
	v1, err := ParseSemVer("v0.1.0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	v2, err := ParseSemVer("0.2.0-beta.1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	v3, err := ParseSemVer("0.2.0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if v1.Compare(v2) >= 0 {
		t.Fatalf("expected %s < %s", v1, v2)
	}
	if v2.Compare(v3) >= 0 {
		t.Fatalf("expected prerelease %s < release %s", v2, v3)
	}

	if _, err := ParseSemVer("invalid"); err == nil {
		t.Fatal("expected error for invalid semver")
	}
}

func TestEvaluateThreeTierLevels(t *testing.T) {
	manifest := RemoteManifest{
		LatestVersion: "1.5.0",
		PromptVersion: "1.3.0",
		ForceVersion:  "1.1.0",
	}

	cases := []struct {
		cur  string
		want UpdateLevel
	}{
		{"1.0.9", UpdateForce},
		{"1.1.0", UpdatePrompt},
		{"1.2.5", UpdatePrompt},
		{"1.3.0", UpdateOptional},
		{"1.4.9", UpdateOptional},
		{"1.5.0", UpdateNone},
		{"1.6.0", UpdateNone},
	}

	for _, tc := range cases {
		res, err := Evaluate(tc.cur, manifest)
		if err != nil {
			t.Fatalf("Evaluate(%s) failed: %v", tc.cur, err)
		}
		if res.Level != tc.want {
			t.Fatalf("Evaluate(%s) level = %v, want %v", tc.cur, res.Level, tc.want)
		}
	}
}

func TestValidateManifestRejectsOutOfOrder(t *testing.T) {
	bad := RemoteManifest{
		LatestVersion: "1.0.0",
		PromptVersion: "1.2.0",
		ForceVersion:  "1.0.0",
	}
	if err := ValidateManifest(bad); err == nil {
		t.Fatal("expected monotonicity error when prompt > latest")
	}
}

func TestFetchBytesHelper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"latest_version":"0.2.0","prompt_version":"0.2.0","force_version":"0.1.0"}`))
	}))
	defer srv.Close()

	body, code, err := fetchBytes(context.Background(), srv.Client(), srv.URL, "application/json")
	if err != nil || code != 200 || len(body) == 0 {
		t.Fatalf("fetchBytes failed: code=%d err=%v", code, err)
	}
}
