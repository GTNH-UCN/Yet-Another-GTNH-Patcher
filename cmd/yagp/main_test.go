package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

type doctorTransport func(*http.Request) (*http.Response, error)

func (f doctorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDoctorSeparatesLocalAndRemoteDiagnostics(t *testing.T) {
	for _, local := range []string{"invalid directory", "broken state", "disabled patch", "interrupted translation"} {
		t.Run(local, func(t *testing.T) {
			cfg := config.Default()
			cfg.GameDir = t.TempDir()
			if local == "invalid directory" {
				cfg.GameDir = filepath.Join(cfg.GameDir, "file")
				if err := os.WriteFile(cfg.GameDir, []byte("not a directory"), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				for _, dir := range []string{"mods", "config/GregTech"} {
					if err := os.MkdirAll(filepath.Join(cfg.GameDir, dir), 0700); err != nil {
						t.Fatal(err)
					}
				}
				body := "broken"
				if local == "interrupted translation" {
					body = `{"translation_pending":true}`
				}
				if err := os.WriteFile(filepath.Join(cfg.GameDir, patcher.StateFileName), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if local == "disabled patch" {
				cfg.ModPatchRepo = ""
			}
			var probeCtx context.Context
			stages := map[string]context.Context{}
			client := &http.Client{Transport: doctorTransport(func(r *http.Request) (*http.Response, error) {
				if _, ok := r.Context().Deadline(); !ok || r.Context().Err() != nil {
					t.Fatal("each network diagnostic needs a fresh deadline")
				}
				if probeCtx == nil || probeCtx.Err() != context.Canceled {
					t.Fatal("probe context must be closed without canceling subsequent diagnostics")
				}
				stage, body := "", ""
				switch {
				case strings.HasSuffix(r.URL.Path, "/version.json"):
					stage, body = "version", `{"latest_version":"2.0.0","prompt_version":"1.0.0","force_version":"1.0.0"}`
				case strings.HasSuffix(r.URL.Path, "/releases/latest"):
					stage, body = "translation", `{"tag_name":"v-test","assets":[{"name":"translation.zip","size":12,"browser_download_url":"https://example.test/translation.zip"}]}`
				case strings.HasSuffix(r.URL.Path, "/commits/main"):
					stage, body = "patch", `{"sha":"`+strings.Repeat("a", 40)+`"}`
				case strings.HasSuffix(r.URL.Path, "/manifest.json"):
					stage, body = "patch", `{"schema_version":2,"files":[{"path":"mods/test.jar","sha256":"`+strings.Repeat("b", 64)+`","size":12}],"directories":[]}`
				default:
					t.Fatalf("unexpected request: %s", r.URL)
				}
				for previous, ctx := range stages {
					if previous != stage && ctx.Err() != context.Canceled {
						t.Fatalf("previous diagnostic %s still active during %s", previous, stage)
					}
				}
				stages[stage] = r.Context()
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}
			var out bytes.Buffer
			writeDoctorReport(&out, cfg, "config.json", proxy.State{}, client, func(ctx context.Context, _ proxy.State) netclient.ProbeResult {
				probeCtx = ctx
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("probe needs an independent deadline")
				}
				return netclient.ProbeResult{Reachable: true}
			})
			report := out.String()
			for _, want := range []string{"版本自检: 本地", "汉化仓库: 最新 Release v-test"} {
				if !strings.Contains(report, want) {
					t.Fatalf("missing %q:\n%s", want, report)
				}
			}
			if local == "invalid directory" {
				if !strings.Contains(report, "目录校验: valid=false") {
					t.Fatal(report)
				}
			} else if local == "interrupted translation" {
				if !strings.Contains(report, "上次汉化未完成") {
					t.Fatal(report)
				}
			} else if !strings.Contains(report, "实例状态: 读取失败") {
				t.Fatal(report)
			}
			if local == "disabled patch" {
				if stages["patch"] != nil || !strings.Contains(report, "Patch 仓库: 已停用") {
					t.Fatal(report)
				}
			} else if !strings.Contains(report, "main "+strings.Repeat("a", 40)) {
				t.Fatal(report)
			}
			for stage, ctx := range stages {
				if ctx.Err() != context.Canceled {
					t.Fatalf("diagnostic %s context not released", stage)
				}
			}
		})
	}
}
