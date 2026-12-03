package tui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestPatchStatusUsesRealCheckFailures(t *testing.T) {
	for _, kind := range []string{"commit", "local state", "manifest"} {
		t.Run(kind, func(t *testing.T) {
			gameDir := ""
			if kind == "local state" {
				gameDir = t.TempDir()
				if err := os.WriteFile(filepath.Join(gameDir, patcher.StateFileName), []byte("broken"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			client := &http.Client{Transport: testRoundTrip(func(r *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, `{"sha":"`+strings.Repeat("a", 40)+`"}`
				if kind == "commit" {
					status, body = http.StatusServiceUnavailable, "unavailable"
				} else if strings.HasSuffix(r.URL.Path, "manifest.json") {
					body = `{"schema_version":2,"files":[]}`
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}
			check, err := patcher.CheckModPatch(context.Background(), client, "owner/repo", gameDir)
			if err == nil {
				t.Fatal("fixture must fail the real check")
			}
			m := readyTestModel(t)
			next, _ := m.Update(remotePatchCheckMsg{generation: m.remoteGeneration, modPatch: check, modPatchErr: err})
			m = next.(Model)
			badge, description := m.formatModPatchStatus()
			want := "查询失败"
			if kind == "manifest" {
				want = "清单不可用"
			}
			if !strings.Contains(badge, want) || description == "" || !strings.Contains(m.logs[len(m.logs)-1].Message, err.Error()) {
				t.Fatalf("failure not actionable: %q %q %v", badge, description, m.logs)
			}
		})
	}
}

func TestRemovalPagesFromContinueFollowVisiblePage(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {96, 28}, {100, 30}, {160, 45}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := readyTestModel(t)
			m.screen = ScreenModRemoval
			m.width, m.height = size[0], size[1]
			for i := 0; i < 100; i++ {
				m.removalPaths = append(m.removalPaths, fmt.Sprintf("nested/%03d-extra.jar", i))
			}
			m.removalIgnore = make([]bool, len(m.removalPaths))
			m.removalCursor = len(m.removalPaths)
			firstPage := m.removalPageSize()
			next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
			m = next.(Model)
			if cmd != nil || m.removalScroll != firstPage || m.removalCursor != firstPage {
				t.Fatalf("PgDn must enter next visible page: scroll=%d cursor=%d", m.removalScroll, m.removalCursor)
			}
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
			m = next.(Model)
			next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
			m = next.(Model)
			if cmd != nil || m.removalScroll != 0 || m.removalCursor != 0 {
				t.Fatalf("PgUp from Continue must use viewport: scroll=%d cursor=%d", m.removalScroll, m.removalCursor)
			}
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
			m = next.(Model)
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
			m = next.(Model)
			if m.removalCursor != 0 {
				t.Fatal("PgUp at first page must stay on first file")
			}
			for i := 0; i < 100; i++ {
				next, _ = m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
				m = next.(Model)
			}
			if m.removalCursor != 99 || m.removalScroll != 99 {
				t.Fatal("PgDn at last page must stay on last file")
			}
			view := m.View()
			if m.windowTooSmall() || lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "继续") || !strings.Contains(view, "删除/忽略") {
				t.Fatalf("existing confirmation layout changed:\n%s", view)
			}
		})
	}
}

func TestPatchRevisionsRemainVisibleInExistingCards(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {96, 28}, {100, 30}, {200, 50}} {
		m := readyTestModel(t)
		m.width, m.height = size[0], size[1]
		m.menuCursor = 2 // 窄窗口保留当前选中项说明。
		check := patcher.ModPatchCheck{Mode: patcher.ModPatchManifest, Ready: true, LocalVersion: strings.Repeat("a", 40), RemoteVersion: strings.Repeat("b", 40), StatusNote: "main 完整清单就绪（299 个文件，仅下载变化项）"}
		next, _ := m.Update(remotePatchCheckMsg{generation: m.remoteGeneration, modPatch: check})
		m = next.(Model)
		view := m.View()
		for _, revision := range []string{check.LocalVersion, check.RemoteVersion} {
			if !strings.Contains(view, revision[:12]) || !strings.Contains(strings.Join(m.fullLogLines(), ""), revision) {
				t.Fatalf("revision missing at %v:\n%s", size, view)
			}
		}
		if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "╭") {
			t.Fatalf("card layout changed at %v:\n%s", size, view)
		}
	}
}

func TestForceAfterInitialDirectoryReturnsToUsablePage(t *testing.T) {
	for _, valid := range []bool{true, false} {
		m := readyTestModel(t)
		m.prevScreen, m.screen = ScreenGameDir, ScreenGameDir
		if valid {
			next, _ := m.acceptDirectoryResult(dirValidationMsg{generation: m.dirGeneration, confirm: true, result: m.confirmedDir})
			m = next.(Model)
			if m.prevScreen != ScreenDashboard {
				t.Fatal("confirmed initial directory retained stale return page")
			}
		} else {
			m.confirmedDir = gamedir.Result{}
		}
		m.dirInput.Blur()
		m.busy, m.taskGeneration = true, 3
		next, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateForce}})
		m = next.(Model)
		next, _ = m.Update(taskDoneMsg{generation: 3, taskKind: "cleanup"})
		m = next.(Model)
		next, _ = m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateNone}})
		m = next.(Model)
		if valid && m.screen != ScreenDashboard || !valid && (m.screen != ScreenGameDir || !m.dirInput.Focused()) {
			t.Fatalf("unusable return page: valid=%v screen=%v focused=%v", valid, m.screen, m.dirInput.Focused())
		}
	}
}

func TestDirectoryProxyHintDoesNotAdvertiseInputShortcut(t *testing.T) {
	m := readyTestModel(t).openGameDirScreen()
	m.dirInput.SetValue("")
	if strings.Contains(m.renderDirectBanner(m.cardWidth()), "[s]") {
		t.Fatal("directory input cannot advertise s as a shortcut")
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if next.(Model).dirInput.Value() != "s" {
		t.Fatal("directory text input changed")
	}
	m.screen = ScreenDashboard
	if !strings.Contains(m.renderDirectBanner(m.cardWidth()), "[s]") {
		t.Fatal("dashboard proxy shortcut missing")
	}
}

func TestDirectoryCandidatesKeepPlatformCaseSemantics(t *testing.T) {
	first := filepath.Join(t.TempDir(), "GTNH")
	other := filepath.Join(filepath.Dir(first), "gtnh")
	got := mergeDirCandidates([]string{first}, []string{first, other})
	want := 2
	if runtime.GOOS == "windows" {
		want = 1
	}
	if len(got) != want || got[0] != first {
		t.Fatalf("candidate spelling or case semantics lost: %v", got)
	}
}
