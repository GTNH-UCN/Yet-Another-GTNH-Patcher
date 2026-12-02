package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type testRoundTrip func(*http.Request) (*http.Response, error)

func (f testRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 通过真实准备接口生成名单，所有网络与文件仅限测试服务器和临时目录。
func preparedTestModel(t *testing.T, clear bool) (Model, *patcher.PreparedModPatch) {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"mods", "config"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	localNames := []string{"ysmu-3.1.jar", "Custom.jar"}
	remotePath := "mods/ysmu-3.1__yagp__.jar"
	if clear {
		localNames = []string{"old__yagp__.jar", "__yagp__legacy.jar", "Custom.jar"}
		remotePath = "config/new.cfg"
	}
	for _, name := range localNames {
		if err := os.WriteFile(filepath.Join(dir, "mods", name), []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	body := []byte("new")
	hash := sha256.Sum256(body)
	var base string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1", "assets": []map[string]any{{"name": "manifest.json", "browser_download_url": base + "/manifest.json"}}})
		case r.URL.Path == "/manifest.json":
			_ = json.NewEncoder(w).Encode(patcher.PatchManifest{Version: "v1", Files: []patcher.PatchManifestFile{{Path: remotePath, SHA256: hex.EncodeToString(hash[:]), Size: int64(len(body)), URL: base + "/file"}}})
		case r.URL.Path == "/file":
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	base = server.URL
	serverURL, _ := url.Parse(base)
	client := &http.Client{Transport: testRoundTrip(func(r *http.Request) (*http.Response, error) {
		copy := r.Clone(r.Context())
		u := *r.URL
		u.Scheme, u.Host = serverURL.Scheme, serverURL.Host
		copy.URL = &u
		return http.DefaultTransport.RoundTrip(copy)
	})}
	check, err := patcher.CheckModPatch(context.Background(), client, "owner/repo", dir)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := patcher.PrepareModPatch(context.Background(), proxy.State{}, 1, check, dir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prepared.Close() })
	cfg := config.Default()
	cfg.GameDir = dir
	cfg.ProxyMode = config.ProxyModeDirect
	cfg.DownloadThreads = 1
	m := NewModel(cfg, filepath.Join(t.TempDir(), "config.json"))
	m.confirmedDir = gamedir.Result{Valid: true, CleanedPath: dir, Kind: gamedir.KindGTNHVerified}
	m.dirValidation = m.confirmedDir
	m.screen = ScreenDashboard
	m.initialUpdatePending = false
	m.updateLoading = false
	m.dirPending = false
	m.busy = true
	m.taskGeneration = 1
	return m, prepared
}

func finishTestTask(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for m.busy {
		if cmd == nil {
			t.Fatal("busy task has no completion command")
		}
		next, nextCmd := m.Update(cmd())
		m, cmd = next.(Model), nextCmd
	}
	return m
}

func TestPreparedConfirmationCancelStopsWholeFlow(t *testing.T) {
	for _, kind := range []string{"all", "modpatch"} {
		for _, clear := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "-legacy", true: "-clear"}[clear], func(t *testing.T) {
				m, p := preparedTestModel(t, clear)
				next, cmd := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: kind, prepared: p})
				m = next.(Model)
				if cmd != nil || m.busy || m.screen != ScreenLegacyMods || m.legacyContinue {
					t.Fatal("prepared flow must stop for default-cancel confirmation")
				}
				if m.clearManaged != clear {
					t.Fatal("incorrect confirmation type")
				}
				if strings.Contains(m.View(), "Custom.jar") || lipgloss.Height(m.View()) > m.height {
					t.Fatal("confirmation must show exact bounded list")
				}
				names := append([]string(nil), m.legacyMods...)
				next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
				m = next.(Model)
				if !m.busy || m.prepared != nil {
					t.Fatal("cancel must transfer prepared resource to cleanup worker")
				}
				m = finishTestTask(t, m, cmd)
				if m.screen != ScreenDashboard {
					t.Fatal("cancel must return to dashboard")
				}
				if _, err := os.Stat(filepath.Join(p.GameDir, patcher.StateFileName)); !os.IsNotExist(err) {
					t.Fatal("cancel must not install translation or patch")
				}
				if _, err := patcher.ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err == nil {
					t.Fatal("cancel must close plan")
				}
				for _, name := range names {
					if _, err := os.Stat(filepath.Join(p.GameDir, "mods", name)); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestPreparedConfirmationAppliesExactClearList(t *testing.T) {
	m, p := preparedTestModel(t, true)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", prepared: p})
	m = next.(Model)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = next.(Model)
	m = finishTestTask(t, m, cmd)
	for _, name := range p.ClearManagedNames {
		if _, err := os.Stat(filepath.Join(p.GameDir, "mods", name)); !os.IsNotExist(err) {
			t.Fatalf("approved file retained: %s", name)
		}
	}
	if got, err := os.ReadFile(filepath.Join(p.GameDir, "mods", "Custom.jar")); err != nil || string(got) != "original" {
		t.Fatal("unmanaged file changed")
	}
	if got, err := os.ReadFile(filepath.Join(p.GameDir, "config", "new.cfg")); err != nil || string(got) != "new" {
		t.Fatalf("patch not installed: %q %v", got, err)
	}
}

func TestPreparedConfirmationChangedListFailsBeforeWrites(t *testing.T) {
	m, p := preparedTestModel(t, false)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", prepared: p})
	m = next.(Model)
	if err := os.WriteFile(filepath.Join(p.GameDir, "mods", "msbf-v1.0.jar"), []byte("new manual"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = finishTestTask(t, next.(Model), cmd)
	if _, err := os.Stat(filepath.Join(p.GameDir, "mods", "ysmu-3.1__yagp__.jar")); !os.IsNotExist(err) {
		t.Fatal("changed approval list must prevent installation")
	}
	if !strings.Contains(strings.Join(m.fullLogLines(), ""), "实例已变化") {
		t.Fatal("missing actionable change error")
	}
}

func TestPromptDefersAndForceCleansPreparedFlow(t *testing.T) {
	m, p := preparedTestModel(t, false)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "all", prepared: p})
	m = next.(Model)
	next, cmd := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdatePrompt}})
	m = next.(Model)
	if cmd != nil || m.screen != ScreenLegacyMods || !m.pendingUpdatePrompt {
		t.Fatal("recommendation must not interrupt confirmation")
	}
	next, cmd = m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateForce}})
	m = next.(Model)
	if !m.busy || m.prepared != nil || m.screen == ScreenForceUpdate {
		t.Fatal("force screen must wait for resource cleanup")
	}
	m = finishTestTask(t, m, cmd)
	if m.screen != ScreenForceUpdate {
		t.Fatal("force screen missing after cleanup")
	}
	if _, err := patcher.ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err == nil {
		t.Fatal("force must close plan")
	}
}
