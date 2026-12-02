package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func legacyTestModel(t *testing.T) Model {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ysmu-3.1.jar", "pico8-0.4.1.jar", "Custom.jar"} {
		if err := os.WriteFile(filepath.Join(dir, "mods", name), []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Model{
		cfg: config.Default(), styles: DefaultStyles(), width: 96, height: 28,
		dirValidation: gamedir.Result{Valid: true, CleanedPath: dir},
	}
}

func TestLegacyConfirmationCancelsBothPatchActions(t *testing.T) {
	for _, action := range []int{1, 2} {
		for _, key := range []tea.KeyMsg{{Type: tea.KeyEnter}, {Type: tea.KeyEsc}, {Type: tea.KeyRunes, Runes: []rune("n")}} {
			m := legacyTestModel(t)
			next, cmd := m.triggerDashboardAction(action)
			m = next.(Model)
			if cmd != nil || m.busy || m.screen != ScreenLegacyMods || m.legacyContinue {
				t.Fatalf("action %d must wait with cancel selected: %+v", action, m)
			}
			view := m.View()
			for _, text := range []string{"检测到存在手动安装的附属Mod，将会删除Mod并由YAGP进行管理，是否继续？", "ysmu-3.1.jar", "pico8-0.4.1.jar"} {
				// 样式可能按终端宽度折行，保留所需中文及完整文件名。
				if !strings.Contains(strings.Join(strings.Fields(view), ""), strings.ReplaceAll(text, " ", "")) {
					t.Fatalf("confirmation missing %q:\n%s", text, view)
				}
			}
			if strings.Contains(view, "Custom.jar") || lipgloss.Height(view) > m.height {
				t.Fatalf("list must only show detected files and fit terminal (%d rows):\n%s", lipgloss.Height(view), view)
			}
			next, cmd = m.Update(key)
			m = next.(Model)
			if cmd != nil || m.busy || m.screen != ScreenDashboard || len(m.legacyMods) != 0 || m.legacyTask != "" {
				t.Fatal("cancel must stop pending task and discard approval")
			}
			for _, name := range []string{"ysmu-3.1.jar", "pico8-0.4.1.jar", "Custom.jar"} {
				b, err := os.ReadFile(filepath.Join(m.dirValidation.CleanedPath, "mods", name))
				if err != nil || string(b) != "original" {
					t.Fatalf("cancel altered %s: %q, %v", name, b, err)
				}
			}
		}
	}
}

func TestLegacyConfirmationRechecksChangedList(t *testing.T) {
	m := legacyTestModel(t)
	next, _ := m.startSyncModPatch(nil)
	m = next.(Model)
	if err := os.WriteFile(filepath.Join(m.dirValidation.CleanedPath, "mods", "msbf-v1.0.jar"), []byte("new old mod"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = next.(Model)
	if cmd != nil || m.busy || m.screen != ScreenLegacyMods || len(m.legacyMods) != 3 || m.legacyContinue {
		t.Fatal("newly detected mod must require a new confirmation before starting")
	}
	if !m.prepareLegacyMods("modpatch", m.legacyMods) {
		t.Fatal("unchanged explicitly confirmed list should be accepted")
	}
}

func TestLegacyListScrollAndUpdateModalPriority(t *testing.T) {
	m := legacyTestModel(t)
	m.height = 23
	next, _ := m.startUpdateAll(nil)
	m = next.(Model)
	if !strings.Contains(m.View(), "pico8-0.4.1.jar") {
		t.Fatal("first page must show sorted first filename")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	m = next.(Model)
	if !strings.Contains(m.View(), "ysmu-3.1.jar") {
		t.Fatal("last page must be reachable")
	}
	next, _ = m.Update(appUpdateCheckMsg{result: version.CheckResult{Level: version.UpdatePrompt}})
	m = next.(Model)
	if m.screen != ScreenUpdateModal {
		t.Fatal("version prompt must retain priority")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if m.screen != ScreenLegacyMods || m.legacyTask != "all" {
		t.Fatal("closing version prompt must restore pending migration")
	}
	next, _ = m.Update(appUpdateCheckMsg{result: version.CheckResult{Level: version.UpdateForce}})
	m = next.(Model)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = next.(Model)
	if cmd != nil || m.busy || m.screen != ScreenForceUpdate {
		t.Fatal("force update must block migration confirmation")
	}
}

func TestJMSyncLegacyAppearsInConfirmationAndCanBeCanceled(t *testing.T) {
	m := legacyTestModel(t)
	const name = "jmsync-build-5-main.1+32e22c89d4.jar"
	path := filepath.Join(m.dirValidation.CleanedPath, "mods", name)
	if err := os.WriteFile(path, []byte("manual jmsync"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, cmd := m.startSyncModPatch(nil)
	m = next.(Model)
	if cmd != nil || m.screen != ScreenLegacyMods || !strings.Contains(m.View(), name) {
		t.Fatal("manual JMSync must be listed before any patch starts")
	}
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if cmd != nil || m.busy || m.screen != ScreenDashboard {
		t.Fatal("canceling JMSync takeover must stop the patch")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "manual jmsync" {
		t.Fatalf("cancel changed manual JMSync: %q, %v", got, err)
	}
}
