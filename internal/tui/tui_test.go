package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	tea "github.com/charmbracelet/bubbletea"
)

func TestDirectModeRendersRedWarningAndForceUpdateIntercepts(t *testing.T) {
	cfg := config.Default()
	cfg.ProxyMode = config.ProxyModeDirect

	m := NewModel(cfg, filepath.Join(t.TempDir(), "config.json"))
	view := m.View()

	if !strings.Contains(view, "直连模式（未使用代理）") {
		t.Fatalf("expected direct mode warning in TUI view, got:\n%s", view)
	}

	// 模拟收到强制升级消息，验证立即切入强制升级拦截界面
	nextModel, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration,
		result: version.CheckResult{
			CurrentVersion: "0.1.0",
			Level:          version.UpdateForce,
			Manifest: version.RemoteManifest{
				LatestVersion: "0.3.0",
				PromptVersion: "0.2.0",
				ForceVersion:  "0.2.0",
				ReleaseURL:    "https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases",
				Changelog:     []string{"重大补丁协议升级"},
			},
		},
	})
	forced := nextModel.(Model)
	if forced.screen != ScreenForceUpdate {
		t.Fatalf("expected ScreenForceUpdate, got %v", forced.screen)
	}
	forcedView := forced.View()
	if !strings.Contains(forcedView, "需要强制升级客户端版本") {
		t.Fatalf("expected force update banner in view, got:\n%s", forcedView)
	}
}

func TestUpdatePolicyControlsNavigation(t *testing.T) {
	manifest := version.RemoteManifest{
		LatestVersion: "0.3.0", PromptVersion: "0.2.0", ForceVersion: "0.1.0",
		ReleaseURL: "https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/latest",
	}
	for _, tc := range []struct {
		name, current string
		level         version.UpdateLevel
		screen        Screen
	}{
		{"force", "0.0.9", version.UpdateForce, ScreenForceUpdate},
		{"prompt", "0.1.0", version.UpdatePrompt, ScreenUpdateModal},
		{"optional", "0.2.0", version.UpdateOptional, ScreenDashboard},
		{"current", "0.3.0", version.UpdateNone, ScreenDashboard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.ProxyMode = config.ProxyModeDirect
			m := NewModel(cfg, filepath.Join(t.TempDir(), "config.json"))
			m.screen = ScreenDashboard
			m.confirmedDir.Valid = true
			result, err := version.Evaluate(tc.current, manifest)
			if err != nil || result.Level != tc.level {
				t.Fatalf("policy result: %+v %v", result, err)
			}
			next, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: result})
			m = next.(Model)
			if m.screen != tc.screen || m.updateLoading {
				t.Fatalf("update screen=%v loading=%v", m.screen, m.updateLoading)
			}
			switch tc.level {
			case version.UpdateForce:
				// 普通菜单按键不能绕过强制升级页，打开下载页只返回命令，不启动浏览器。
				for _, key := range []string{"1", "2", "3", "s"} {
					next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
					if next.(Model).screen != ScreenForceUpdate || cmd != nil || next.(Model).busy {
						t.Fatalf("key %q bypassed force update", key)
					}
				}
				_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
				if cmd == nil {
					t.Fatal("force update must offer a download link")
				}
			case version.UpdatePrompt:
				next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
				if next.(Model).screen != ScreenDashboard || cmd != nil {
					t.Fatal("recommended update cannot be dismissed")
				}
			case version.UpdateOptional:
				if !strings.Contains(m.View(), "↑ 新版 v0.3.0") {
					t.Fatal("optional update badge missing")
				}
			}
		})
	}
}
