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
