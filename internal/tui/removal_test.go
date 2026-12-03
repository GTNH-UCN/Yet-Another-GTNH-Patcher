package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
	localNames := []string{"ysmu-3.1.jar", "Custom.jar", "nested/extra.ogg"}
	remotePath := "mods/ysmu-3.2.jar"
	if clear {
		localNames = []string{"old__yagp__.jar", "__yagp__legacy.jar", "Custom.jar"}
	}
	for _, name := range localNames {
		path := filepath.Join(dir, "mods", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 目标文件已匹配，界面集成测试只执行本地清理；下载由 patcher 测试覆盖。
	body := []byte("new")
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(remotePath)), body, 0o644); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(body)
	const commit = "1111111111111111111111111111111111111111"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"sha": commit})
		case "/owner/repo/" + commit + "/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 2, "directories": []string{}, "files": []map[string]any{{"path": remotePath, "sha256": hex.EncodeToString(hash[:]), "size": len(body)}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	serverURL, _ := url.Parse(server.URL)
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
	prepared, err := patcher.PrepareModPatch(context.Background(), proxy.State{}, 1, check, dir)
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
		t.Run(kind, func(t *testing.T) {
			m, p := preparedTestModel(t, false)
			next, cmd := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: kind, prepared: p})
			m = next.(Model)
			if cmd != nil || m.busy || m.screen != ScreenModRemoval || m.removalCursor != len(m.removalPaths) {
				t.Fatal("prepared flow must stop with Continue focused")
			}
			if !strings.Contains(m.View(), "Custom.jar") || lipgloss.Height(m.View()) > m.height {
				t.Fatal("confirmation must show unmanaged files in a bounded list")
			}
			names := append([]string(nil), m.removalPaths...)
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyHome})
			next, _ = next.(Model).Update(tea.KeyMsg{Type: tea.KeyRight})
			next, cmd = next.(Model).Update(tea.KeyMsg{Type: tea.KeyEsc})
			m = next.(Model)
			if !m.busy || m.prepared != nil {
				t.Fatal("cancel must transfer prepared resource to cleanup worker")
			}
			m = finishTestTask(t, m, cmd)
			if m.screen != ScreenDashboard {
				t.Fatal("cancel must return to dashboard")
			}
			for _, path := range []string{patcher.StateFileName, "mods/.yagcignore"} {
				if _, err := os.Stat(filepath.Join(p.GameDir, path)); !os.IsNotExist(err) {
					t.Fatal("cancel must not save state or ignore choices")
				}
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

func TestPreparedConfirmationDefaultEnterDeletesAllCandidates(t *testing.T) {
	m, p := preparedTestModel(t, true)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", prepared: p})
	m = next.(Model)
	for _, ignored := range m.removalIgnore {
		if ignored {
			t.Fatal("default choice must delete")
		}
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = finishTestTask(t, next.(Model), cmd)
	for _, name := range p.RemovalPaths {
		if _, err := os.Stat(filepath.Join(p.GameDir, "mods", name)); !os.IsNotExist(err) {
			t.Fatalf("approved file retained: %s", name)
		}
	}
	if got, err := os.ReadFile(filepath.Join(p.GameDir, "mods", "ysmu-3.2.jar")); err != nil || string(got) != "new" {
		t.Fatalf("target changed: %q %v", got, err)
	}
	if !strings.Contains(strings.Join(m.fullLogLines(), ""), "旧文件备份与手动恢复记录") {
		t.Fatal("backup location must be visible after application")
	}
}

func TestPreparedConfirmationPersistsIndividualIgnore(t *testing.T) {
	m, p := preparedTestModel(t, false)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", prepared: p})
	m = next.(Model)
	index := slices.Index(m.removalPaths, "Custom.jar")
	if index < 0 {
		t.Fatal("custom mod missing from candidates")
	}
	m.removalCursor = index
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = next.(Model)
	if !m.removalIgnore[index] || !strings.Contains(m.View(), "忽略 1") {
		t.Fatal("individual ignore not reflected in view")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	next, cmd := next.(Model).Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = finishTestTask(t, next.(Model), cmd)
	if got, err := os.ReadFile(filepath.Join(p.GameDir, "mods", "Custom.jar")); err != nil || string(got) != "original" {
		t.Fatal("ignored mod changed")
	}
	if got, err := os.ReadFile(filepath.Join(p.GameDir, "mods", ".yagcignore")); err != nil || !strings.Contains(string(got), "Custom.jar") {
		t.Fatalf("ignore not persisted: %q %v", got, err)
	}
	for _, name := range p.RemovalPaths {
		if name != "Custom.jar" {
			if _, err := os.Stat(filepath.Join(p.GameDir, "mods", filepath.FromSlash(name))); !os.IsNotExist(err) {
				t.Fatalf("unignored file retained: %s", name)
			}
		}
	}
}

func TestPreparedConfirmationChangedListFailsBeforeWrites(t *testing.T) {
	m, p := preparedTestModel(t, false)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", prepared: p})
	m = next.(Model)
	if err := os.WriteFile(filepath.Join(p.GameDir, "mods", "msbf-v1.0.jar"), []byte("new manual"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = finishTestTask(t, next.(Model), cmd)
	for _, name := range p.RemovalPaths {
		if _, err := os.Stat(filepath.Join(p.GameDir, "mods", filepath.FromSlash(name))); err != nil {
			t.Fatalf("changed approval list must prevent deletion: %s", name)
		}
	}
	if !strings.Contains(strings.Join(m.fullLogLines(), ""), "变化") {
		t.Fatal("missing actionable change error")
	}
}

func TestPromptDefersAndForceCleansPreparedFlow(t *testing.T) {
	m, p := preparedTestModel(t, false)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "all", prepared: p})
	m = next.(Model)
	next, cmd := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdatePrompt}})
	m = next.(Model)
	if cmd != nil || m.screen != ScreenModRemoval || !m.pendingUpdatePrompt {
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

func TestRemovalLongListNavigationAndResize(t *testing.T) {
	m := readyTestModel(t)
	m.screen = ScreenModRemoval
	for i := 0; i < 200; i++ {
		m.removalPaths = append(m.removalPaths, fmt.Sprintf("nested/%03d-extra-resource.ogg", i))
	}
	m.removalIgnore = make([]bool, len(m.removalPaths))
	m.removalCursor = len(m.removalPaths)
	for _, size := range [][2]int{{80, 24}, {96, 28}} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = next.(Model)
		for _, key := range []tea.KeyType{tea.KeyHome, tea.KeyRight, tea.KeyPgDown, tea.KeyDown, tea.KeyPgUp, tea.KeyEnd, tea.KeyUp} {
			next, cmd := m.Update(tea.KeyMsg{Type: key})
			m = next.(Model)
			if cmd != nil {
				t.Fatal("navigation must not apply the patch")
			}
			if m.removalCursor < len(m.removalPaths) && (m.removalCursor < m.removalScroll || m.removalCursor >= m.removalScroll+m.removalPageSize()) {
				t.Fatal("selected row scrolled out of view")
			}
			view := m.View()
			if strings.Contains(view, "请放大终端") || lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height {
				t.Fatalf("long list overflow at %v:\n%s", size, view)
			}
		}
	}
	if !m.removalIgnore[0] || m.removalCursor != len(m.removalPaths)-1 {
		t.Fatal("choices or final navigation lost")
	}
}

func TestFailedPatchReportsBackupAndPartialChanges(t *testing.T) {
	m := readyTestModel(t)
	m.busy = true
	m.taskGeneration = 5
	next, _ := m.Update(taskDoneMsg{
		generation: 5,
		taskKind:   "modpatch",
		modSt:      &patcher.SyncStats{Updated: 1, BackupPath: "/instance/.yagp-backups/operation"},
		err:        errors.New("simulated disk error"),
	})
	logs := strings.Join(next.(Model).fullLogLines(), "\n")
	for _, text := range []string{"已应用部分变更", "simulated disk error", "/instance/.yagp-backups/operation"} {
		if !strings.Contains(logs, text) {
			t.Fatalf("missing failure context: %s", text)
		}
	}
	if strings.Contains(logs, "Mod/Config 同步完成") {
		t.Fatal("partial failure reported success")
	}
}

func TestRemovalVisualLayoutAndRowEnter(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 30}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := readyTestModel(t)
			m.screen = ScreenModRemoval
			m.confirmedDir.CleanedPath = "/GTNH/client"
			m.removalPaths = []string{
				"OpenSecurity/sounds/alarms/" + strings.Repeat("long-name-", 10) + "alarm.ogg",
				"中文目录/自定义音效/" + strings.Repeat("很长的文件名", 10) + ".ogg",
			}
			for i := 0; i < 120; i++ {
				m.removalPaths = append(m.removalPaths, fmt.Sprintf("nested/%03d-extra.jar", i))
			}
			m.removalIgnore = make([]bool, len(m.removalPaths))
			m.removalCursor = len(m.removalPaths)
			prepared := &patcher.PreparedModPatch{}
			m.prepared = prepared
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			view := m.View()
			if m.windowTooSmall() || lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height {
				t.Fatalf("confirmation clipped:\n%s", view)
			}
			for _, text := range []string{"▸ 继续", "[删除]  忽略", "PgUp/PgDn", "Esc", "删除 122"} {
				if !strings.Contains(view, text) {
					t.Fatalf("missing visible control %q:\n%s", text, view)
				}
			}
			t.Logf("Default confirmation (%dx%d):\n%s", size[0], size[1], view)
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyHome})
			next, cmd := next.(Model).Update(tea.KeyMsg{Type: tea.KeyEnter})
			m = next.(Model)
			if cmd != nil || m.busy || m.prepared != prepared || m.screen != ScreenModRemoval || !m.removalIgnore[0] {
				t.Fatal("Enter on a file row must only toggle its ignore choice")
			}
			if !strings.Contains(m.View(), "▸  删除  [忽略]") || strings.Contains(m.View(), "▸ 继续") {
				t.Fatalf("row focus or choice unclear:\n%s", m.View())
			}
			next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			m = next.(Model)
			if cmd != nil || m.removalIgnore[0] {
				t.Fatal("second row Enter must restore Delete without applying")
			}
		})
	}
}
