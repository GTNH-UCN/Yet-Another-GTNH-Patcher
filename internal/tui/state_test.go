package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func readyTestModel(t *testing.T) Model {
	t.Helper()
	cfg := config.Default()
	cfg.GameDir = t.TempDir()
	cfg.ProxyMode = config.ProxyModeDirect
	m := NewModel(cfg, filepath.Join(t.TempDir(), "config.json"))
	m.confirmedDir = gamedir.Result{Valid: true, CleanedPath: cfg.GameDir, Kind: gamedir.KindGTNHVerified}
	m.dirValidation = m.confirmedDir
	m.screen = ScreenDashboard
	m.initialUpdatePending = false
	m.updateLoading = false
	m.dirPending = false
	return m
}

func TestInitialVersionCheckBlocksAllTaskEntries(t *testing.T) {
	for _, action := range []int{0, 1, 2} {
		m := readyTestModel(t)
		m.initialUpdatePending = true
		next, cmd := m.triggerDashboardAction(action)
		if next.(Model).busy || cmd != nil {
			t.Fatalf("action %d bypassed initial version check", action)
		}
	}
	m := readyTestModel(t)
	m.initialUpdatePending = true
	next, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, err: errors.New("offline")})
	if next.(Model).initialUpdatePending {
		t.Fatal("failed version check must preserve offline fail-open policy")
	}
}

func TestLateCancelReportsActualCompletion(t *testing.T) {
	m := readyTestModel(t)
	m.busy = true
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	next, _ = m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", modSt: &patcher.SyncStats{Removed: 1, BackupPath: "备份目录"}})
	logs := strings.Join(next.(Model).fullLogLines(), "")
	if strings.Contains(logs, "已取消当前任务") || !strings.Contains(logs, "清理 1") || !strings.Contains(logs, "备份目录") {
		t.Fatalf("完成后才收到的取消被当作未执行: %s", logs)
	}
}

func TestIncompleteTranslationShowsRecoveryAction(t *testing.T) {
	m := readyTestModel(t)
	if err := patcher.SaveState(m.confirmedDir.CleanedPath, patcher.InstanceState{TranslationTag: "v1", TranslationPending: true}); err != nil {
		t.Fatal(err)
	}
	// 令远端查询在请求前失败，仍应展示本地恢复提示，并在日志保留查询错误。
	m.cfg.TranslationRepo, m.cfg.ModPatchRepo = "", ""
	cmd := m.refreshRemote()
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.transErr == "" || !strings.Contains(strings.Join(m.fullLogLines(), ""), m.transErr) {
		t.Fatal("汉化查询错误未进入完整日志")
	}
	badge, hint := m.formatTranslationStatus()
	if !strings.Contains(badge, "未完成") || !strings.Contains(hint, "按 2") {
		t.Fatalf("缺少恢复说明: %q %q", badge, hint)
	}
}

func TestBusyProgressKeepsLatestStage(t *testing.T) {
	m := readyTestModel(t)
	sent := make(chan struct{})
	next, cmd := m.launchTask("modpatch", "apply", "进度测试", func(_ context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error) {
		defer close(sent)
		for range 40 {
			report(patcher.StageProgress{Stage: "download"})
		}
		report(patcher.StageProgress{Stage: "verify", Percent: 0.99})
		return taskDoneMsg{}, nil
	})
	m = next.(Model)
	<-sent
	for m.busy {
		next, cmd = m.Update(cmd())
		m = next.(Model)
	}
	if m.curProgress.Stage != "verify" {
		t.Fatalf("进度队列丢失最后阶段: %+v", m.curProgress)
	}
}

func TestPartialFailureWarnsBeforeStartingGame(t *testing.T) {
	m := readyTestModel(t)
	m.busy = true
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "all", transComplete: true, modSt: &patcher.SyncStats{Updated: 1, BackupPath: "备份目录"}, err: &os.PathError{Op: "write", Path: "临时文件", Err: syscall.ENOSPC}})
	logs := strings.Join(next.(Model).fullLogLines(), "")
	for _, want := range []string{"临时文件", "磁盘空间", "不要启动游戏", "备份目录"} {
		if !strings.Contains(logs, want) {
			t.Errorf("缺少 %s: %s", want, logs)
		}
	}
}

func TestUnverifiedUpdateNeverClaimsLatest(t *testing.T) {
	for _, unpublished := range []bool{false, true} {
		m := readyTestModel(t)
		m.updateResult = &version.CheckResult{Level: version.UpdateNone, Unpublished: unpublished}
		if !unpublished {
			next, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, err: errors.New("offline")})
			m = next.(Model)
		}
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
		m = next.(Model)
		for _, size := range [][2]int{{100, 35}, {80, 20}, {45, 10}} {
			m.width, m.height = size[0], size[1]
			view := m.View()
			if strings.Contains(view, "已是最新") || strings.Contains(view, "无需升级") || strings.Contains(view, "o 下载") || !strings.Contains(view, "未能确认") {
				t.Errorf("检测失败或未发布时错误宣称已最新: %s", view)
			}
		}
		if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")}); cmd != nil {
			t.Error("下载地址为空仍尝试打开")
		}
	}
}

func TestFailedRecheckKeepsKnownForceRequirement(t *testing.T) {
	m := readyTestModel(t)
	next, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateForce, Manifest: version.RemoteManifest{LatestVersion: "3.0.0", ForceVersion: "2.1.0", ReleaseURL: "https://example.test/new"}}})
	m = next.(Model)
	next, _ = m.Update(appUpdateCheckMsg{generation: m.updateGeneration, err: errors.New("offline")})
	m = next.(Model)
	if m.screen != ScreenForceUpdate || m.canStartTask() || !strings.Contains(m.View(), "检查失败") {
		t.Fatalf("复查失败丢失已知兼容性要求: %s", m.View())
	}
}

func TestForceAndQuitWaitForWorkerCleanup(t *testing.T) {
	for _, quit := range []bool{false, true} {
		t.Run(map[bool]string{false: "force", true: "quit"}[quit], func(t *testing.T) {
			m := readyTestModel(t)
			started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			next, waitCmd := m.launchTask("translation", "apply", "test", func(ctx context.Context, _ func(patcher.StageProgress)) (taskDoneMsg, error) {
				close(started)
				<-ctx.Done()
				close(canceled)
				<-release
				return taskDoneMsg{}, ctx.Err()
			})
			m = next.(Model)
			<-started
			var msg tea.Msg = appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateForce}}
			if quit {
				msg = tea.KeyMsg{Type: tea.KeyCtrlC}
			}
			next, cmd := m.Update(msg)
			m = next.(Model)
			<-canceled
			if cmd != nil || !m.busy || m.screen == ScreenForceUpdate {
				t.Fatal("must wait for cleanup before quit/force page")
			}
			close(release)
			next, cmd = m.Update(waitCmd())
			m = next.(Model)
			if m.busy {
				t.Fatal("worker completion did not end busy state")
			}
			if quit {
				if cmd == nil {
					t.Fatal("missing quit after cleanup")
				}
				if _, ok := cmd().(tea.QuitMsg); !ok {
					t.Fatal("expected quit command")
				}
			} else if m.screen != ScreenForceUpdate {
				t.Fatal("missing force screen after cleanup")
			}
		})
	}
}

func TestPromptDefersWhileTaskRunsAndForceCanBeLifted(t *testing.T) {
	m := readyTestModel(t)
	m.busy = true
	m.taskGeneration = 3
	next, cmd := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdatePrompt}})
	m = next.(Model)
	if cmd != nil || m.screen != ScreenDashboard || !m.pendingUpdatePrompt {
		t.Fatal("prompt interrupted task")
	}
	next, _ = m.Update(taskDoneMsg{generation: 3, taskKind: "cleanup"})
	m = next.(Model)
	if m.screen != ScreenUpdateModal {
		t.Fatal("prompt not shown after task")
	}
	next, _ = m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateForce}})
	m = next.(Model)
	next, _ = m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateNone}})
	m = next.(Model)
	if m.screen == ScreenForceUpdate {
		t.Fatal("force policy removed but page remains locked")
	}
}

func TestOldNetworkResponsesCannotOverwriteNewState(t *testing.T) {
	m := readyTestModel(t)
	m.updateGeneration = 4
	m.probeGeneration = 4
	m.remoteGeneration = 4
	for _, msg := range []tea.Msg{
		appUpdateCheckMsg{generation: 3, result: version.CheckResult{Level: version.UpdateForce}},
		proxyProbeMsg{generation: 3, probe: netclient.ProbeResult{Reachable: true}},
		remotePatchCheckMsg{generation: 3, translation: &patcher.TranslationCheck{LocalTag: "old-instance"}},
	} {
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	if m.forceRequired() || m.probeResult != nil || m.transCheck != nil {
		t.Fatal("stale result overwrote current snapshot")
	}
}

func TestStalePreparedResultClosesBeforeQuit(t *testing.T) {
	m, p := preparedTestModel(t, false)
	m.busy = false
	m.taskGeneration = 9
	next, cleanup := m.Update(taskDoneMsg{generation: 8, prepared: p})
	m = next.(Model)
	if cleanup == nil || m.pendingCleanup != 1 {
		t.Fatal("stale resource must be closed")
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = next.(Model)
	if cmd != nil {
		t.Fatal("quit must wait for stale cleanup")
	}
	next, cmd = m.Update(cleanup())
	m = next.(Model)
	if m.pendingCleanup != 0 || cmd == nil {
		t.Fatal("cleanup completion must release quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("expected quit")
	}
	if _, err := patcher.ApplyPreparedModPatch(context.Background(), p, nil, nil, nil); err == nil {
		t.Fatal("stale plan still usable")
	}
}

func TestSettingsSaveFailureDoesNotCommitOrClaimSuccess(t *testing.T) {
	m := readyTestModel(t).openSettingsScreen()
	m.cfgPath = t.TempDir()
	m.editThreads = 16
	before := m.cfg.DownloadThreads
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.cfg.DownloadThreads != before || m.screen != ScreenSettings || cmd != nil {
		t.Fatal("failed save committed settings")
	}
	for _, entry := range m.logs {
		if strings.Contains(entry.Message, "设置已保存") {
			t.Fatal("failed save reported success")
		}
	}
	if !strings.Contains(m.logs[len(m.logs)-1].Message, "设置未保存") {
		t.Fatal("missing save error")
	}
}

func TestDirectoryResultsBelongToInputAndConfirmation(t *testing.T) {
	m := readyTestModel(t).openGameDirScreen()
	m.dirInput.SetValue("first")
	_ = m.scheduleDirectory(false, 0)
	old := m.dirGeneration
	m.dirInput.SetValue("second")
	_ = m.scheduleDirectory(true, 0)
	current := m.dirGeneration
	next, _ := m.Update(dirValidationMsg{generation: old, result: gamedir.Result{Valid: true, CleanedPath: "first"}, confirm: true})
	m = next.(Model)
	if m.cfg.GameDir == "first" || m.screen != ScreenGameDir {
		t.Fatal("old validation committed obsolete input")
	}
	dir := t.TempDir()
	next, _ = m.Update(dirValidationMsg{generation: current, result: gamedir.Result{Valid: true, CleanedPath: dir}, confirm: true})
	m = next.(Model)
	if m.cfg.GameDir != dir || m.screen != ScreenDashboard || m.confirmedDir.CleanedPath != dir {
		t.Fatal("confirmed current result not committed")
	}
	// View 使用缓存；即使路径并不存在，不能在渲染时重做校验改变返回提示。
	m = m.openGameDirScreen()
	m.confirmedDir.CleanedPath = filepath.Join(dir, "not-present")
	if !strings.Contains(m.View(), "Esc 返回") {
		t.Fatal("view did not use confirmed validation cache")
	}
}

func TestDirectorySuggestionsSurviveSelectionAndScroll(t *testing.T) {
	m := readyTestModel(t).openGameDirScreen()
	m.dirInput.SetValue("outer")
	next, _ := m.Update(dirValidationMsg{generation: m.dirGeneration, result: gamedir.Result{Suggestions: []string{"old-instance", "new-instance"}}})
	m = next.(Model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(Model)
	if m.dirInput.Value() != "old-instance" {
		t.Fatal("first suggestion not selected")
	}
	next, _ = m.Update(dirValidationMsg{generation: m.dirGeneration, result: gamedir.Result{Valid: true, CleanedPath: "old-instance"}})
	m = next.(Model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(Model)
	if m.dirInput.Value() != "new-instance" {
		t.Fatal("sibling suggestions were discarded")
	}
	m.dirCandidates = []string{"one", "two", "three", "four", "five", "six"}
	m.dirCursor = 4
	m.dirInput.SetValue("five")
	if !strings.Contains(m.View(), "▸ five") || strings.Contains(m.View(), "  one") {
		t.Fatal("candidate window did not follow cursor")
	}
}

func TestClipboardMessagesReachAllInputs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix fake clipboard executable; Windows uses the same input-message routing")
	}
	dir := t.TempDir()
	// clipboard 的 Unix 命令在包初始化时选择；覆盖所有候选，仅提供测试内容。
	for _, name := range []string{"xclip", "xsel", "wl-paste", "termux-clipboard-get", "powershell.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nprintf 'review-pasted-path\\r\\n'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	unsupported := clipboard.Unsupported
	clipboard.Unsupported = false
	t.Cleanup(func() { clipboard.Unsupported = unsupported })
	paste := textinput.Paste()
	control := textinput.New()
	control.Focus()
	control, _ = control.Update(paste)
	if control.Value() != "review-pasted-path" {
		t.Fatalf("clipboard fixture failed: %q", control.Value())
	}
	for _, field := range []int{-1, 1, 4} {
		m := readyTestModel(t)
		if field == -1 {
			m = m.openGameDirScreen()
			m.dirInput.SetValue("")
		} else {
			m = m.openSettingsScreen()
			m.settingField = field
			m.syncSettingsFocus()
			m.customProxyInput.SetValue("")
			m.modRepoInput.SetValue("")
		}
		next, _ := m.Update(paste)
		m = next.(Model)
		actual := m.dirInput.Value()
		if field == 1 {
			actual = m.customProxyInput.Value()
		}
		if field == 4 {
			actual = m.modRepoInput.Value()
		}
		if actual != control.Value() {
			t.Fatalf("field %d dropped paste: %q", field, actual)
		}
		if field == -1 && !m.dirPending {
			t.Fatal("pasted directory must be validated")
		}
	}
}

func TestCompactLayoutsRemainVisibleAndBounded(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {96, 28}} {
		for _, screen := range []Screen{ScreenDashboard, ScreenSettings, ScreenGameDir} {
			m := readyTestModel(t)
			if screen == ScreenSettings {
				m = m.openSettingsScreen()
			}
			if screen == ScreenGameDir {
				m = m.openGameDirScreen()
			}
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			for _, busy := range []bool{false, true} {
				if busy && screen != ScreenDashboard {
					continue
				}
				m.busy = busy
				m.busyTitle = "下载补丁"
				m.curProgress.Description = "正在下载"
				view := m.View()
				if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || strings.Contains(view, "请放大终端") {
					t.Fatalf("screen %v busy %v at %v overflows (%dx%d):\n%s", screen, busy, size, lipgloss.Width(view), lipgloss.Height(view), view)
				}
				if busy && (!strings.Contains(view, "目标实例") || !strings.Contains(view, "Esc 取消任务")) {
					t.Fatal("busy target/cancel hidden")
				}
			}
		}
	}
}

func TestLongConfirmationNeverApprovesHiddenList(t *testing.T) {
	m, p := preparedTestModel(t, true)
	next, _ := m.Update(taskDoneMsg{generation: m.taskGeneration, taskKind: "modpatch", prepared: p})
	m = next.(Model)
	m.removalPaths = []string{strings.Repeat("long-name-", 23) + "__yagp__.jar", strings.Repeat("另一个模组", 30) + "__yagp__.jar"}
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	view := m.View()
	if lipgloss.Width(view) > 80 || lipgloss.Height(view) > 24 {
		t.Fatal("long confirmation exceeds terminal")
	}
	if strings.Contains(view, "请放大终端") {
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil || next.(Model).prepared == nil {
			t.Fatal("hidden list was approved")
		}
	}
	// 超长单行无法完整展示时仍须关闭确认路径。
	m.removalPaths = []string{strings.Repeat("非常长", 300)}
	if !m.windowTooSmall() {
		t.Fatal("fixture must exceed available space")
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || next.(Model).prepared == nil {
		t.Fatal("overflow fallback invisibly approved deletion")
	}
}

func TestCompleteErrorLogAndTinyViewport(t *testing.T) {
	m := readyTestModel(t)
	m.appendLog("err", strings.Repeat("long/path/", 30)+"ROOT_CAUSE_DISK_FULL")
	m.screen = ScreenLogs
	if !strings.Contains(strings.Join(m.fullLogLines(), ""), "ROOT_CAUSE_DISK_FULL") {
		t.Fatal("full log lost error suffix")
	}
	for _, size := range [][2]int{{80, 24}, {20, 6}, {4, 2}} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = next.(Model)
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
		m = next.(Model)
		if view := m.View(); lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height {
			t.Fatalf("logs exceed viewport %v", size)
		}
	}
}

func TestTranslationFetchFailureIsNotReportedAsApplied(t *testing.T) {
	m := readyTestModel(t)
	m.busy = true
	m.taskGeneration = 2
	next, _ := m.Update(taskDoneMsg{generation: 2, taskKind: "translation", transSt: &patcher.SyncStats{}, err: errors.New("release lookup failed")})
	m = next.(Model)
	for _, entry := range m.logs {
		if entry.Level == "ok" {
			t.Fatalf("failed lookup reported success: %s", entry.Message)
		}
	}
}

func TestUpgradePagesFitCompactTerminalWithLongChangelog(t *testing.T) {
	for _, screen := range []Screen{ScreenForceUpdate, ScreenUpdateModal} {
		m := readyTestModel(t)
		m.screen = screen
		m.updateResult = &version.CheckResult{Level: version.UpdateForce, Manifest: version.RemoteManifest{LatestVersion: "0.3.0", ForceVersion: "0.3.0", ReleaseURL: "https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v0.3.0", Changelog: []string{strings.Repeat("详细更新说明", 50), "第二项", "第三项"}}}
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = next.(Model)
		view := m.View()
		if strings.Contains(view, "请放大终端") || !strings.Contains(view, "下载") || lipgloss.Width(view) > 80 || lipgloss.Height(view) > 24 {
			t.Fatalf("upgrade page %v overflows:\n%s", screen, view)
		}
	}
}

func TestPatchErrorsKeepManifestFailureDistinct(t *testing.T) {
	m := readyTestModel(t)
	m.modPatchErr = "invalid manifest"
	m.modPatchCheck = patcher.ModPatchCheck{Mode: patcher.ModPatchManifest, StatusNote: "清单路径不合法"}
	badge, _ := m.formatModPatchStatus()
	if !strings.Contains(badge, "清单不可用") {
		t.Fatal("manifest error lost specific status")
	}
	m.modPatchCheck = patcher.ModPatchCheck{}
	badge, _ = m.formatModPatchStatus()
	if !strings.Contains(badge, "查询失败") {
		t.Fatal("network error mislabeled unconfigured")
	}
}

func TestCandidateWizardFitsActualHeightAndKeepsControls(t *testing.T) {
	for _, size := range [][2]int{{80, 20}, {80, 24}, {96, 28}} {
		for _, outer := range []bool{false, true} {
			m := readyTestModel(t).openGameDirScreen()
			m.dirCandidates = []string{"/games/one/.minecraft", "/games/two/.minecraft", "/games/three/.minecraft", "/games/four/.minecraft", "/games/five/.minecraft", "/games/six/.minecraft"}
			m.dirCursor = 4
			m.dirInput.SetValue(m.dirCandidates[4])
			m.dirValidation = gamedir.Result{Valid: true, Kind: gamedir.KindGTNHVerified, Summary: "校验通过（标准 .minecraft 目录 · 命中 GregTech 配置、GTNH 核心模组）"}
			if outer {
				m.dirValidation = gamedir.Result{Kind: gamedir.KindLauncherOuter, Summary: "检测到开启了版本隔离，GTNH 本体位于 versions 子目录中，请按 Tab 定位到隔离目录", Suggestions: []string{m.dirCandidates[0]}}
			}
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			view := m.View()
			if m.windowTooSmall() || lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "▸ /games/five/.minecraft") {
				t.Fatalf("candidate window at %v outer=%v did not fit or hid selection:\n%s", size, outer, view)
			}
			next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyDown})
			if cmd == nil || next.(Model).dirInput.Value() != m.dirCandidates[5] {
				t.Fatalf("candidate navigation blocked at %v outer=%v", size, outer)
			}
			next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if cmd == nil || !next.(Model).dirPending {
				t.Fatalf("directory confirmation blocked at %v outer=%v", size, outer)
			}
		}
	}
}

func TestExpandedUpgradePagesFallBackToUsableCompactCard(t *testing.T) {
	for _, screen := range []Screen{ScreenForceUpdate, ScreenUpdateModal} {
		for _, size := range [][2]int{{96, 40}, {120, 50}} {
			m := readyTestModel(t)
			m.screen = screen
			m.updateResult = &version.CheckResult{Level: version.UpdateForce, Manifest: version.RemoteManifest{LatestVersion: "0.3.0", ForceVersion: "0.3.0", ReleaseURL: "https://github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/releases/tag/v0.3.0", Changelog: []string{strings.Repeat("详细更新说明", 100), strings.Repeat("第二项说明", 100), strings.Repeat("第三项说明", 100)}}}
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			view := m.View()
			if m.windowTooSmall() || lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || !strings.Contains(view, "下载") {
				t.Fatalf("expanded upgrade card %v at %v hid controls:\n%s", screen, size, view)
			}
			_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
			if cmd == nil {
				t.Fatalf("download key swallowed on screen %v at %v", screen, size)
			}
		}
	}
}

func TestForceRequirementLiftedWhileReadingLogsUpdatesReturnTarget(t *testing.T) {
	for _, level := range []version.UpdateLevel{version.UpdateNone, version.UpdateOptional} {
		for _, validDir := range []bool{true, false} {
			m := readyTestModel(t)
			m.confirmedDir.Valid = validDir
			next, _ := m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: version.UpdateForce}})
			m = next.(Model)
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
			m = next.(Model)
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l")})
			m = next.(Model)
			next, _ = m.Update(appUpdateCheckMsg{generation: m.updateGeneration, result: version.CheckResult{Level: level}})
			m = next.(Model)
			if m.screen != ScreenLogs {
				t.Fatal("policy update interrupted log reading")
			}
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			m = next.(Model)
			expected := ScreenDashboard
			if !validDir {
				expected = ScreenGameDir
			}
			if m.screen != expected {
				t.Fatalf("removed force policy restored wrong screen: got %v want %v", m.screen, expected)
			}
		}
	}
}

func TestLongProxyHeaderCannotLockSettings(t *testing.T) {
	raw := "http://" + strings.Repeat("a", 50) + "." + strings.Repeat("b", 30) + ".example.com:7890"
	for _, size := range [][2]int{{80, 24}, {96, 28}} {
		for _, loading := range []bool{true, false} {
			m := readyTestModel(t)
			m.cfg.ProxyMode = config.ProxyModeCustom
			m.cfg.CustomProxyURL = raw
			m.proxyState = proxy.Resolve(config.ProxyModeCustom, raw)
			if !m.proxyState.UsingProxy {
				t.Fatal("fixture must be a valid proxy URL")
			}
			m.probeLoading = loading
			m.probeResult = &netclient.ProbeResult{Reachable: false, ErrMessage: "offline"}
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			if view := m.View(); m.windowTooSmall() || lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height {
				t.Fatalf("long proxy header overflows %v:\n%s", size, view)
			}
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
			m = next.(Model)
			if m.screen != ScreenSettings || m.customProxyInput.Value() != raw || m.windowTooSmall() {
				t.Fatal("long proxy must remain editable in settings")
			}
		}
	}
}

func TestLongDirectoryErrorRemainsEditableAndKeepsFullLog(t *testing.T) {
	for _, size := range [][2]int{{80, 20}, {80, 24}, {96, 28}} {
		m := readyTestModel(t).openGameDirScreen()
		next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = next.(Model)
		path := "/games/" + strings.Repeat("路径", 180)
		m.dirInput.SetValue(path)
		// Linux 的 ENAMETOOLONG 会返回包含原路径的完整错误，其他平台也可能返回长诊断。
		summary := "无法访问该路径: stat " + path + ": file name too long"
		next, _ = m.Update(dirValidationMsg{generation: m.dirGeneration, result: gamedir.Result{Kind: gamedir.KindInvalid, Summary: summary}, confirm: true})
		m = next.(Model)
		if view := m.View(); m.windowTooSmall() || lipgloss.Width(view) > size[0] || lipgloss.Height(view) > size[1] || !strings.Contains(view, "file name too long") {
			t.Fatalf("long validation error blocked correction at %v:\n%s", size, view)
		}
		if m.logs[len(m.logs)-1].Message != summary {
			t.Fatal("display abbreviation discarded full diagnostic")
		}
		before := m.dirInput.Value()
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
		m = next.(Model)
		if m.dirInput.Value() == before || !m.dirPending {
			t.Fatal("cannot edit and revalidate invalid path")
		}
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if next.(Model).screen != ScreenDashboard {
			t.Fatal("cannot leave directory editor after error")
		}
	}
}

func TestCandidateNavigationStartsAtBoundaryWithoutSelection(t *testing.T) {
	for _, tc := range []struct {
		key  tea.KeyType
		want string
	}{{tea.KeyUp, "three"}, {tea.KeyDown, "one"}, {tea.KeyTab, "one"}} {
		m := readyTestModel(t).openGameDirScreen()
		m.dirCandidates = []string{"one", "two", "three"}
		m.dirInput.SetValue("typed-path")
		m.dirCursor = -1
		next, cmd := m.Update(tea.KeyMsg{Type: tc.key})
		m = next.(Model)
		if m.dirInput.Value() != tc.want || cmd == nil || !m.dirPending {
			t.Fatalf("key %v from no selection chose %q, want %q", tc.key, m.dirInput.Value(), tc.want)
		}
	}
}

func TestDashboardKeepsVisualCardsAtSupportedSizes(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {96, 28}, {110, 24}, {120, 35}} {
		for _, busy := range []bool{false, true} {
			m := readyTestModel(t)
			m.confirmedDir.LayoutLabel = "标准 .minecraft"
			m.busy, m.busyTitle = busy, "下载补丁"
			m.curProgress.Description = "正在下载受管 Mod"
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			view := m.View()
			if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height {
				t.Fatalf("cards overflow at %v busy=%v:\n%s", size, busy, view)
			}
			for _, text := range []string{"目标实例", "游戏路径:", "最近状态日志", "标准 .minecraft"} {
				if !strings.Contains(view, text) {
					t.Fatalf("missing %q at %v busy=%v:\n%s", text, size, busy, view)
				}
			}
			if strings.Count(view, "╭") < 3 || strings.Count(view, "╰") < 3 {
				t.Fatalf("card borders lost at %v busy=%v:\n%s", size, busy, view)
			}
			if busy {
				if !strings.Contains(view, "下载补丁") || !strings.Contains(view, "Esc 取消任务") {
					t.Fatal("progress or cancellation hidden")
				}
			} else {
				for _, text := range []string{"补丁管理与操作", "[1] 一键全部", "[2] 更新", "[3] 同步", "[d]", "[s]", "[r]"} {
					if !strings.Contains(view, text) {
						t.Fatalf("menu entry %q missing at %v", text, size)
					}
				}
				if size[1] >= 35 && !strings.Contains(view, "重新检测客户端更新、汉化 Release") {
					t.Fatal("large window unnecessarily hid menu details")
				}
			}
		}
	}
}

func TestUpdateCardKeepsFullDetailsWhenSpaceAllows(t *testing.T) {
	for _, screen := range []Screen{ScreenForceUpdate, ScreenUpdateModal} {
		for _, size := range [][2]int{{80, 24}, {96, 28}, {120, 35}} {
			m := readyTestModel(t)
			m.screen = screen
			m.updateResult = &version.CheckResult{Level: version.UpdatePrompt, Manifest: version.RemoteManifest{LatestVersion: "0.3.0", ForceVersion: "0.2.0", ReleaseURL: "https://github.com/owner/repo/releases/tag/v0.3.0", Changelog: []string{"修复下载问题"}}}
			next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m = next.(Model)
			view := m.View()
			if lipgloss.Width(view) > m.width || lipgloss.Height(view) > m.height || strings.Count(view, "╭") < 1 {
				t.Fatalf("update card invalid at %v:\n%s", size, view)
			}
			if screen == ScreenUpdateModal && !strings.Contains(view, "更新说明：") {
				t.Fatal("short release notes unnecessarily compacted")
			}
			if size[1] >= 28 && !strings.Contains(view, "最近状态日志") {
				t.Fatal("update page hid logs despite available space")
			}
			if size[1] >= 35 && screen == ScreenForceUpdate && !strings.Contains(view, "版本更新内容：") {
				t.Fatal("force page lost original details")
			}
		}
	}
}

func TestSmallOrdinaryPagesKeepEditingAndEscape(t *testing.T) {
	for _, screen := range []Screen{ScreenGameDir, ScreenSettings} {
		m := readyTestModel(t)
		if screen == ScreenGameDir {
			m = m.openGameDirScreen()
		} else {
			m = m.openSettingsScreen()
			m.settingField = 1
			m.customProxyInput.Focus()
		}
		next, _ := m.Update(tea.WindowSizeMsg{Width: 25, Height: 8})
		m = next.(Model)
		if strings.Contains(m.View(), "请放大终端") {
			t.Fatal("ordinary input replaced by blocking size notice")
		}
		before := m.dirInput.Value()
		if screen == ScreenSettings {
			before = m.customProxyInput.Value()
		}
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
		m = next.(Model)
		after := m.dirInput.Value()
		if screen == ScreenSettings {
			after = m.customProxyInput.Value()
		}
		if before == after {
			t.Fatal("small window swallowed text input")
		}
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if next.(Model).screen != ScreenDashboard {
			t.Fatal("small window swallowed escape")
		}
	}
}
