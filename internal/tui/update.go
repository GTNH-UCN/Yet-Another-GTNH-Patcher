package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/patcher"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const dashboardMenuCount = 6

// Update 处理输入、后台结果及任务资源所有权的转移。
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		inner := max(1, m.cardWidth()-8)
		m.dirInput.Width = inner
		m.customProxyInput.Width = max(1, inner-3)
		m.modRepoInput.Width = max(1, inner-3)
		m.progressBar.Width = inner
		if m.screen == ScreenModRemoval {
			m.keepRemovalCursorVisible()
		}
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case appUpdateCheckMsg:
		if msg.generation != m.updateGeneration {
			return m, nil
		}
		m.updateLoading, m.initialUpdatePending = false, false
		if msg.err != nil {
			m.updateErr = msg.err.Error()
			m.appendLog("warn", "在线版本检测失败: "+msg.err.Error())
			return m, nil
		}
		m.updateErr = ""
		res := msg.result
		m.updateResult = &res
		switch res.Level {
		case version.UpdateForce:
			m.pendingUpdatePrompt = false
			m.appendLog("err", fmt.Sprintf("当前客户端低于最低版本 v%s，请先升级", res.Manifest.ForceVersion))
			if m.busy || m.prepared != nil {
				return m.cancelFlow(false)
			}
			if m.screen != ScreenForceUpdate && m.screen != ScreenUpdateModal {
				m.prevScreen = m.screen
			}
			m.screen = ScreenForceUpdate
		case version.UpdatePrompt:
			m.appendLog("warn", "发现重要推荐更新 v"+res.Manifest.LatestVersion)
			if m.busy || m.prepared != nil {
				m.pendingUpdatePrompt = true
			} else {
				if m.screen != ScreenForceUpdate && m.screen != ScreenUpdateModal {
					m.prevScreen = m.screen
				}
				m.screen = ScreenUpdateModal
			}
		default:
			m.pendingUpdatePrompt = false
			if m.screen == ScreenForceUpdate {
				m.restoreScreen()
			} else if m.screen == ScreenLogs && m.prevScreen == ScreenForceUpdate {
				// 日志页可能在重查期间打开，返回时也不能恢复已解除的强制页。
				m.prevScreen = ScreenDashboard
				if !m.confirmedDir.Valid {
					m.prevScreen = ScreenGameDir
				}
			}
			if res.Level == version.UpdateOptional {
				m.appendLog("info", "发现可用新版本 v"+res.Manifest.LatestVersion+"（按 u 查看）")
			}
		}
		return m, nil
	case proxyProbeMsg:
		if msg.generation != m.probeGeneration {
			return m, nil
		}
		m.probeLoading = false
		p := msg.probe
		m.probeResult = &p
		if !p.Reachable {
			m.appendLog("warn", "GitHub 连通性探测异常: "+p.ErrMessage)
		}
		return m, nil
	case remotePatchCheckMsg:
		if msg.generation != m.remoteGeneration {
			return m, nil
		}
		m.checkingRemote = false
		m.transCheck, m.transErr = msg.translation, ""
		if msg.translationErr != nil {
			m.transErr = msg.translationErr.Error()
			m.appendLog("err", "获取汉化包版本失败: "+m.transErr)
		}
		m.modPatchCheck, m.modPatchErr = msg.modPatch, ""
		if msg.modPatchErr != nil {
			m.modPatchErr = msg.modPatchErr.Error()
			m.appendLog("err", "获取 Mod/Config 补丁失败: "+m.modPatchErr)
		} else if msg.modPatch.Ready {
			m.appendLog("info", fmt.Sprintf("Patch 快照：本地 %s → main %s", msg.modPatch.LocalVersion, msg.modPatch.RemoteVersion))
		}
		return m, nil
	case dirDebounceMsg:
		if msg.generation != m.dirGeneration {
			return m, nil
		}
		return m, cmdValidateDirectory(msg.generation, msg.path, false)
	case dirValidationMsg:
		return m.acceptDirectoryResult(msg)
	case taskProgressMsg:
		if msg.generation != m.taskGeneration {
			return m, nil
		}
		m.curProgress = msg.progress
		if m.busy {
			return m, waitTaskEvent(m.taskGeneration, m.progressCh, m.doneCh)
		}
		return m, nil
	case taskDoneMsg:
		if msg.generation != m.taskGeneration {
			if msg.prepared != nil {
				m.pendingCleanup++
				return m, closePreparedCommand(msg.prepared)
			}
			return m, nil
		}
		m.busy, m.cancelTask, m.progressCh, m.doneCh = false, nil, nil, nil
		m.taskPhase = "idle"
		canceled := m.cancelRequested
		m.cancelRequested = false
		if msg.prepared != nil {
			m.prepared = msg.prepared
			m.preparedTask = msg.taskKind
			if msg.err != nil || canceled || m.quitRequested || m.forceRequired() {
				if msg.err != nil {
					m.appendLog("err", "准备补丁失败: "+msg.err.Error())
				}
				return m.discardPrepared()
			}
			m.removalPaths = append([]string(nil), msg.prepared.RemovalPaths...)
			m.removalIgnore = make([]bool, len(m.removalPaths))
			if len(m.removalPaths) > 0 {
				m.removalCursor, m.removalScroll = len(m.removalPaths), 0
				m.screen, m.taskPhase = ScreenModRemoval, "confirm"
				return m, nil
			}
			return m.applyPrepared(nil, nil)
		}
		if msg.err != nil {
			if st := msg.modSt; st != nil && st.BackupPath != "" {
				// 备份阶段也可能中断，目录存在不代表其中的文件和操作记录完整。
				m.appendLog("info", "备份目录（请核对完整性）: "+st.BackupPath)
			}
			changed := msg.transComplete
			if msg.transComplete {
				m.appendLog("ok", "汉化包已更新，但后续补丁同步或清理未完成")
			} else if st := msg.transSt; st != nil && st.Added+st.Updated > 0 {
				changed = true
				m.appendLog("warn", fmt.Sprintf("汉化已应用部分变更：新增 %d，更新 %d", st.Added, st.Updated))
			}
			if st := msg.modSt; st != nil && st.Added+st.Updated+st.Removed > 0 {
				changed = true
				m.appendLog("warn", fmt.Sprintf("Mod/Config 已应用部分变更：新增 %d，更新 %d，清理 %d", st.Added, st.Updated, st.Removed))
			}
			m.appendLog("err", taskFailureMessage(msg.err))
			if changed {
				m.appendLog("warn", "不要启动游戏，请先重新同步或根据备份核对并恢复文件。按 l 查看详情")
			}
		} else {
			// 取消可能晚于成功写入状态，按实际结果报告，不能把已完成的操作说成已取消。
			if canceled && (msg.transSt != nil || msg.modSt != nil) {
				m.appendLog("info", "收到取消请求时任务已完成，已写入的内容保留")
			}
			if st := msg.transSt; st != nil {
				m.appendLog("ok", fmt.Sprintf("汉化包更新完成：新增 %d，更新 %d，未变 %d，过滤 %d", st.Added, st.Updated, st.Unchanged, st.Skipped))
			}
			if st := msg.modSt; st != nil {
				m.appendLog("ok", fmt.Sprintf("Mod/Config 同步完成：新增 %d，更新 %d，未变 %d，清理 %d", st.Added, st.Updated, st.Unchanged, st.Removed))
				if st.BackupPath != "" {
					m.appendLog("info", "旧文件备份与手动恢复记录: "+st.BackupPath)
				}
			}
		}
		if cmd := m.finishFlow(); cmd != nil {
			return m, cmd
		}
		if msg.taskKind != "cleanup" && m.confirmedDir.Valid {
			cmd := m.refreshRemote()
			return m, cmd
		}
		return m, nil
	case preparedClosedMsg:
		m.pendingCleanup--
		if msg.err != nil {
			m.appendLog("err", "清理过期准备结果失败: "+msg.err.Error())
		}
		if m.quitRequested && !m.busy && m.prepared == nil && m.pendingCleanup == 0 {
			return m, tea.Quit
		}
		return m, nil
	case browserOpenedMsg:
		if msg.err != nil {
			m.appendLog("err", fmt.Sprintf("打开浏览器失败 (%v)，请手动访问: %s", msg.err, msg.url))
		} else {
			m.appendLog("info", "已打开下载页面: "+msg.url)
		}
		return m, nil
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m.cancelFlow(true)
		}
		// 过小窗口无法审阅名单，禁止隐藏界面中的确认和安装操作。
		if m.screen == ScreenModRemoval && m.windowTooSmall() {
			if msg.String() == "esc" && (m.busy || m.prepared != nil) {
				return m.cancelFlow(false)
			}
			if msg.String() == "q" && !m.busy {
				return m.cancelFlow(true)
			}
			return m, nil
		}
		switch m.screen {
		case ScreenForceUpdate:
			return m.updateForceScreen(msg)
		case ScreenUpdateModal:
			return m.updateModalScreen(msg)
		case ScreenModRemoval:
			return m.updateModRemovalScreen(msg)
		case ScreenGameDir:
			return m.updateGameDirScreen(msg)
		case ScreenSettings:
			return m.updateSettingsScreen(msg)
		case ScreenLogs:
			return m.updateLogsScreen(msg)
		default:
			return m.updateDashboardScreen(msg)
		}
	}
	// 剪贴板和光标消息并非 KeyMsg，仍须交给获得焦点的输入组件。
	return m.updateFocusedInput(msg)
}

func (m Model) forceRequired() bool {
	return m.updateResult != nil && m.updateResult.Level == version.UpdateForce
}

func taskFailureMessage(err error) string {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	prefix := "任务未完成"
	switch {
	case errors.As(err, &pathErr), errors.As(err, &linkErr):
		prefix += "，请关闭游戏，检查文件占用、写入权限及临时目录和实例所在盘的磁盘空间"
	case errors.Is(err, context.Canceled):
		prefix = "已取消后续操作，已执行的变更不会自动撤销"
	case errors.Is(err, context.DeadlineExceeded):
		prefix += "，请求超时，请检查网络和代理后重试"
	}
	// 取消与清理失败可能同时发生，保留完整错误链。
	return prefix + "。" + err.Error()
}

func (m Model) hasDownloadPage() bool {
	return m.updateResult != nil && !m.updateResult.Unpublished && m.updateResult.Manifest.ReleaseURL != ""
}

func (m *Model) restoreScreen() {
	m.screen = m.prevScreen
	if m.screen == ScreenForceUpdate || m.screen == ScreenUpdateModal || m.screen == ScreenModRemoval {
		m.screen = ScreenDashboard
	}
	if m.screen == ScreenDashboard && !m.confirmedDir.Valid {
		m.screen = ScreenGameDir
	}
	if m.screen == ScreenGameDir {
		m.dirInput.Focus()
	}
}

func (m *Model) finishFlow() tea.Cmd {
	m.removalPaths = nil
	m.preparedTask = ""
	m.removalIgnore = nil
	m.taskPhase = "idle"
	if m.quitRequested && m.pendingCleanup == 0 {
		return tea.Quit
	}
	if m.forceRequired() {
		m.prevScreen = ScreenDashboard
		if !m.confirmedDir.Valid {
			m.prevScreen = ScreenGameDir
		}
		m.screen = ScreenForceUpdate
		return nil
	}
	if m.pendingUpdatePrompt {
		m.pendingUpdatePrompt = false
		m.prevScreen = ScreenDashboard
		m.screen = ScreenUpdateModal
	}
	return nil
}

func (m Model) cancelFlow(quit bool) (tea.Model, tea.Cmd) {
	m.quitRequested = m.quitRequested || quit
	if m.busy {
		m.cancelRequested = true
		m.taskPhase = "cancel"
		m.screen = ScreenDashboard
		if m.cancelTask != nil {
			m.cancelTask()
		}
		return m, nil
	}
	if m.prepared != nil {
		return m.discardPrepared()
	}
	if quit && m.pendingCleanup == 0 {
		return m, tea.Quit
	}
	m.finishFlow()
	return m, nil
}

// 准备资源由模型持有时，取消也通过后台收尾，等待清理完成再退出或切换页面。
func (m Model) discardPrepared() (tea.Model, tea.Cmd) {
	prepared := m.prepared
	m.prepared = nil
	m.removalPaths = nil
	m.removalIgnore = nil
	m.preparedTask = ""
	m.screen = ScreenDashboard
	m.appendLog("info", "已取消本次更新，正在清理暂存文件")
	return m.launchTask("cleanup", "cancel", "清理暂存文件", func(context.Context, func(patcher.StageProgress)) (taskDoneMsg, error) {
		return taskDoneMsg{}, prepared.Close()
	})
}

func closePreparedCommand(p *patcher.PreparedModPatch) tea.Cmd {
	return func() tea.Msg { return preparedClosedMsg{err: p.Close()} }
}

func (m Model) updateForceScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "esc":
		return m.cancelFlow(true)
	case "enter", "o":
		if m.hasDownloadPage() {
			return m, cmdOpenBrowser(m.updateResult.Manifest.ReleaseURL)
		}
	case "r":
		cmd := m.refreshAppUpdate()
		return m, cmd
	case "l":
		m.prevScreen = m.screen
		m.screen = ScreenLogs
		m.logScroll = 0
	}
	return m, nil
}
func (m Model) updateModalScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "enter", " ":
		m.restoreScreen()
	case "o":
		if m.hasDownloadPage() {
			return m, cmdOpenBrowser(m.updateResult.Manifest.ReleaseURL)
		}
	case "q":
		return m.cancelFlow(true)
	}
	return m, nil
}

func (m Model) updateModRemovalScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	count := len(m.removalPaths)
	switch msg.String() {
	case "up", "shift+tab":
		m.removalCursor = (m.removalCursor + count) % (count + 1)
	case "down", "tab":
		m.removalCursor = (m.removalCursor + 1) % (count + 1)
	case "pgup":
		m.pageRemoval(false)
	case "pgdown":
		m.pageRemoval(true)
	case "home":
		m.removalCursor = 0
	case "end":
		m.removalCursor = count
	case "left":
		if m.removalCursor < count {
			m.removalIgnore[m.removalCursor] = false
		}
	case "right":
		if m.removalCursor < count {
			m.removalIgnore[m.removalCursor] = true
		}
	case " ":
		if m.removalCursor < count {
			m.removalIgnore[m.removalCursor] = !m.removalIgnore[m.removalCursor]
		}
	case "esc":
		return m.discardPrepared()
	case "enter":
		if m.removalCursor == count {
			return m.finishRemovalConfirmation()
		}
		m.removalIgnore[m.removalCursor] = !m.removalIgnore[m.removalCursor]
	}
	m.keepRemovalCursorVisible()
	return m, nil
}

// 翻页以当前视口为起点，继续按钮的默认焦点不能使翻页跳到名单末尾。
func (m *Model) pageRemoval(forward bool) {
	count := len(m.removalPaths)
	if count == 0 {
		return
	}
	start := max(0, min(m.removalScroll, count-1))
	if forward {
		start = min(count-1, start+m.removalPageSize())
	} else {
		rows := m.removalAvailableRows()
		end := start
		for start > 0 {
			cost := lipgloss.Height(m.removalRow(start-1, m.cardWidth()))
			if start < end && cost > rows {
				break
			}
			start--
			rows -= cost
			if rows <= 0 {
				break
			}
		}
	}
	m.removalScroll, m.removalCursor = start, start
}

// 长路径按显示宽度换行，滚动范围随当前可见文件的实际行高调整。
func (m *Model) keepRemovalCursorVisible() {
	if m.removalCursor >= len(m.removalPaths) {
		return
	}
	if m.removalCursor < m.removalScroll {
		m.removalScroll = m.removalCursor
	}
	for m.removalScroll < m.removalCursor && m.removalCursor >= m.removalScroll+m.removalPageSize() {
		m.removalScroll++
	}
}

func (m Model) finishRemovalConfirmation() (tea.Model, tea.Cmd) {
	var deletePaths, ignorePaths []string
	for i, path := range m.removalPaths {
		if m.removalIgnore[i] {
			ignorePaths = append(ignorePaths, path)
		} else {
			deletePaths = append(deletePaths, path)
		}
	}
	return m.applyPrepared(deletePaths, ignorePaths)
}

func (m Model) updateGameDirScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if m.confirmedDir.Valid {
			m.dirGeneration++
			m.dirPending = false
			m.dirValidation = m.confirmedDir
			m.dirInput.SetValue(m.confirmedDir.CleanedPath)
			m.dirInput.Blur()
			m.screen = ScreenDashboard
		}
		return m, nil
	case "tab", "down", "up":
		if len(m.dirCandidates) > 0 {
			delta := 1
			if msg.String() == "up" {
				delta = -1
			}
			if m.dirCursor < 0 {
				m.dirCursor = 0
				if delta < 0 {
					m.dirCursor = len(m.dirCandidates) - 1
				}
			} else {
				m.dirCursor = (m.dirCursor + delta + len(m.dirCandidates)) % len(m.dirCandidates)
			}
			m.dirInput.SetValue(m.dirCandidates[m.dirCursor])
			m.dirInput.CursorEnd()
			cmd := m.scheduleDirectory(false, 0)
			return m, cmd
		}
	case "enter":
		cmd := m.scheduleDirectory(true, 0)
		return m, cmd
	}
	return m.updateFocusedInput(msg)
}

func (m Model) updateFocusedInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m.screen {
	case ScreenGameDir:
		before := m.dirInput.Value()
		m.dirInput, cmd = m.dirInput.Update(msg)
		if before != m.dirInput.Value() {
			validationCmd := m.scheduleDirectory(false, 250*time.Millisecond)
			return m, tea.Batch(cmd, validationCmd)
		}
	case ScreenSettings:
		if m.settingField == 1 {
			m.customProxyInput, cmd = m.customProxyInput.Update(msg)
		}
		if m.settingField == 4 {
			m.modRepoInput, cmd = m.modRepoInput.Update(msg)
		}
	}
	return m, cmd
}

func (m *Model) scheduleDirectory(confirm bool, delay time.Duration) tea.Cmd {
	m.dirGeneration++
	m.dirPending = true
	generation, path := m.dirGeneration, m.dirInput.Value()
	if delay == 0 {
		return cmdValidateDirectory(generation, path, confirm)
	}
	return tea.Tick(delay, func(time.Time) tea.Msg { return dirDebounceMsg{generation: generation, path: path} })
}
func cmdValidateDirectory(generation uint64, path string, confirm bool) tea.Cmd {
	return func() tea.Msg {
		return dirValidationMsg{generation: generation, result: gamedir.Validate(path), confirm: confirm}
	}
}
func (m Model) cmdInitialDirectory() tea.Cmd {
	generation, path, recent := m.dirGeneration, m.cfg.GameDir, m.cfg.RecentGameDirs
	return func() tea.Msg {
		candidates := buildDirCandidates(recent)
		result := gamedir.Validate(path)
		if path == "" && len(candidates) > 0 {
			result = gamedir.Validate(candidates[0])
		}
		return dirValidationMsg{generation: generation, result: result, initial: true, confirm: path != "", candidates: candidates}
	}
}
func (m Model) acceptDirectoryResult(msg dirValidationMsg) (tea.Model, tea.Cmd) {
	if msg.generation != m.dirGeneration {
		return m, nil
	}
	m.dirPending = false
	m.dirValidation = msg.result
	if msg.initial {
		m.dirCandidates = msg.candidates
		if m.dirInput.Value() == "" {
			m.dirInput.SetValue(msg.result.CleanedPath)
		}
	}
	if len(msg.result.Suggestions) > 0 {
		m.dirCandidates = mergeDirCandidates(msg.result.Suggestions, m.dirCandidates)
	}
	m.dirCursor = slices.Index(m.dirCandidates, m.dirInput.Value())
	if !msg.confirm || !msg.result.Valid {
		if msg.confirm && !msg.result.Valid {
			m.appendLog("err", msg.result.Summary)
		}
		return m, nil
	}
	m.confirmedDir = msg.result
	m.cfg.SetGameDir(msg.result.CleanedPath)
	if err := m.cfg.Save(m.cfgPath); err != nil {
		m.appendLog("warn", "本次目录已选用，但保存配置失败: "+err.Error())
	}
	m.dirInput.SetValue(msg.result.CleanedPath)
	m.dirInput.Blur()
	m.dirCandidates = mergeDirCandidates([]string{msg.result.CleanedPath}, m.dirCandidates)
	// 启动校验可能晚于版本弹窗，不能覆盖强制升级页面。
	if m.screen == ScreenGameDir {
		m.screen = ScreenDashboard
	}
	if m.prevScreen == ScreenGameDir {
		m.prevScreen = ScreenDashboard
	}
	m.appendLog("ok", "已确认游戏目录: "+msg.result.CleanedPath)
	cmd := m.refreshRemote()
	return m, cmd
}
func mergeDirCandidates(front, old []string) []string {
	out := make([]string, 0, len(front)+len(old))
	seen := make(map[string]bool)
	for _, list := range [][]string{front, old} {
		for _, p := range list {
			key := directoryCandidateKey(p)
			if p != "" && !seen[key] {
				seen[key] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func directoryCandidateKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func (m Model) updateSettingsScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	inText := m.settingField == 1 || m.settingField == 4
	switch msg.String() {
	case "esc":
		m.customProxyInput.Blur()
		m.modRepoInput.Blur()
		m.screen = ScreenDashboard
		return m, nil
	case "up", "shift+tab":
		m.settingField = (m.settingField + 4) % 5
		m.syncSettingsFocus()
		return m, nil
	case "down", "tab":
		m.settingField = (m.settingField + 1) % 5
		m.syncSettingsFocus()
		return m, nil
	case "left":
		if !inText {
			m.adjustSettingOption(-1)
			return m, nil
		}
	case "right", " ":
		if !inText {
			m.adjustSettingOption(1)
			return m, nil
		}
	case "enter", "ctrl+s":
		proxyURL := strings.TrimSpace(m.customProxyInput.Value())
		if m.editProxyMode == config.ProxyModeCustom {
			norm, err := proxy.NormalizeProxyURL(proxyURL)
			if err != nil {
				m.appendLog("err", "自定义代理地址格式有误: "+err.Error())
				return m, nil
			}
			proxyURL = norm
		}
		repo, err := config.NormalizeRepository(m.modRepoInput.Value(), true)
		if err != nil {
			m.appendLog("err", "Mod/Config 仓库格式有误: "+err.Error())
			return m, nil
		}
		candidate := m.cfg
		candidate.ProxyMode = m.editProxyMode
		candidate.CustomProxyURL = proxyURL
		candidate.DownloadThreads = m.editThreads
		candidate.ExcludeRootDocs = m.editExcludeDocs
		candidate.ModPatchRepo = repo
		if err := candidate.Save(m.cfgPath); err != nil {
			m.appendLog("err", "设置未保存: "+err.Error())
			return m, nil
		}
		m.cfg = candidate
		m.customProxyInput.SetValue(proxyURL)
		m.modRepoInput.SetValue(repo)
		m.proxyState = proxy.Resolve(m.cfg.ProxyMode, m.cfg.CustomProxyURL)
		m.customProxyInput.Blur()
		m.modRepoInput.Blur()
		m.screen = ScreenDashboard
		m.appendLog("ok", fmt.Sprintf("设置已保存（%d 线程）", m.cfg.DownloadThreads))
		probeCmd, remoteCmd, appCmd := m.refreshProbe(), m.refreshRemote(), m.refreshAppUpdate()
		return m, tea.Batch(probeCmd, remoteCmd, appCmd)
	}
	return m.updateFocusedInput(msg)
}

func (m *Model) syncSettingsFocus() {
	m.customProxyInput.Blur()
	m.modRepoInput.Blur()
	if m.settingField == 1 {
		m.customProxyInput.Focus()
	} else if m.settingField == 4 {
		m.modRepoInput.Focus()
	}
}

func (m *Model) adjustSettingOption(delta int) {
	switch m.settingField {
	case 0:
		modes := []config.ProxyMode{config.ProxyModeSystem, config.ProxyModeCustom, config.ProxyModeDirect}
		idx := 0
		for i, md := range modes {
			if md == m.editProxyMode {
				idx = i
				break
			}
		}
		idx = (idx + delta + len(modes)) % len(modes)
		m.editProxyMode = modes[idx]
	case 2:
		steps := []int{1, 2, 4, 8, 12, 16, 24, 32}
		idx := 3
		for i, v := range steps {
			if v >= m.editThreads {
				idx = i
				break
			}
		}
		idx = (idx + delta + len(steps)) % len(steps)
		m.editThreads = steps[idx]
	case 3:
		m.editExcludeDocs = !m.editExcludeDocs
	}
}

func (m Model) updateDashboardScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.busy {
		if msg.String() == "esc" {
			return m.cancelFlow(false)
		}
		if msg.String() == "l" {
			m.prevScreen = ScreenDashboard
			m.screen = ScreenLogs
			m.logScroll = 0
		}
		return m, nil
	}
	switch msg.String() {
	case "q":
		return m.cancelFlow(true)
	case "up", "k":
		m.menuCursor = (m.menuCursor + dashboardMenuCount - 1) % dashboardMenuCount
	case "down", "j":
		m.menuCursor = (m.menuCursor + 1) % dashboardMenuCount
	case "1", "2", "3":
		m.menuCursor = int(msg.String()[0] - '1')
		return m.triggerDashboardAction(m.menuCursor)
	case "d":
		return m.openGameDirScreen(), nil
	case "s", "p":
		return m.openSettingsScreen(), nil
	case "r":
		return m.triggerDashboardAction(5)
	case "u":
		if m.updateResult != nil {
			m.prevScreen = ScreenDashboard
			m.screen = ScreenUpdateModal
		} else {
			cmd := m.refreshAppUpdate()
			return m, cmd
		}
	case "l":
		m.prevScreen = ScreenDashboard
		m.screen = ScreenLogs
		m.logScroll = 0
	case "enter", " ":
		return m.triggerDashboardAction(m.menuCursor)
	}
	return m, nil
}
func (m Model) updateLogsScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.screen = m.prevScreen
		if m.screen == ScreenLogs {
			m.screen = ScreenDashboard
		}
		return m, nil
	case "up", "k":
		m.logScroll--
	case "down", "j":
		m.logScroll++
	case "pgup":
		m.logScroll -= max(1, m.height-3)
	case "pgdown":
		m.logScroll += max(1, m.height-3)
	case "home":
		m.logScroll = 0
	case "end":
		m.logScroll = len(m.fullLogLines())
	case "q":
		return m.cancelFlow(true)
	}
	m.logScroll = max(0, min(m.logScroll, max(0, len(m.fullLogLines())-max(1, m.height-3))))
	return m, nil
}
func (m Model) openGameDirScreen() Model {
	m.screen = ScreenGameDir
	m.dirValidation = m.confirmedDir
	m.dirInput.SetValue(m.cfg.GameDir)
	m.dirInput.CursorEnd()
	m.dirInput.Focus()
	m.dirCursor = slices.Index(m.dirCandidates, m.dirInput.Value())
	return m
}
func (m Model) openSettingsScreen() Model {
	m.screen = ScreenSettings
	m.settingField = 0
	m.editProxyMode = m.cfg.ProxyMode
	m.customProxyInput.SetValue(m.cfg.CustomProxyURL)
	m.editThreads = m.cfg.DownloadThreads
	m.editExcludeDocs = m.cfg.ExcludeRootDocs
	m.modRepoInput.SetValue(m.cfg.ModPatchRepo)
	m.syncSettingsFocus()
	return m
}
func (m Model) triggerDashboardAction(index int) (tea.Model, tea.Cmd) {
	switch index {
	case 0:
		return m.startUpdateAll()
	case 1:
		return m.startInstallTranslation()
	case 2:
		return m.startSyncModPatch()
	case 3:
		return m.openGameDirScreen(), nil
	case 4:
		return m.openSettingsScreen(), nil
	case 5:
		m.proxyState = proxy.Resolve(m.cfg.ProxyMode, m.cfg.CustomProxyURL)
		m.appendLog("info", "正在刷新客户端版本、代理与补丁状态")
		probeCmd, appCmd, remoteCmd := m.refreshProbe(), m.refreshAppUpdate(), m.refreshRemote()
		return m, tea.Batch(probeCmd, appCmd, remoteCmd)
	}
	return m, nil
}
func (m *Model) canStartTask() bool {
	if m.busy || m.prepared != nil || m.quitRequested || m.pendingCleanup > 0 {
		return false
	}
	if m.initialUpdatePending {
		m.appendLog("info", "正在检查客户端兼容性，请稍候")
		return false
	}
	if m.forceRequired() {
		m.screen = ScreenForceUpdate
		return false
	}
	if !m.confirmedDir.Valid {
		*m = m.openGameDirScreen()
		return false
	}
	return true
}
func (m Model) startInstallTranslation() (tea.Model, tea.Cmd) {
	if !m.canStartTask() {
		return m, nil
	}
	cfg, pState, gameDir := m.cfg, m.proxyState, m.confirmedDir.CleanedPath
	return m.launchTask("translation", "apply", "更新 GTNH 汉化包", func(ctx context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error) {
		check, err := freshTranslation(ctx, cfg.TranslationRepo, pState)
		if err != nil {
			return taskDoneMsg{}, err
		}
		st, err := patcher.InstallTranslation(ctx, pState, cfg.DownloadThreads, check, gameDir, cfg.ExcludeRootDocs, report)
		return taskDoneMsg{transSt: &st, transComplete: err == nil}, err
	})
}
func freshTranslation(ctx context.Context, repo string, pState proxy.State) (patcher.TranslationCheck, error) {
	client := netclient.NewHTTPClient(pState, 20*time.Second)
	defer client.CloseIdleConnections()
	// 安装时由持有实例句柄的任务读取本地状态，这里只选取远端附件。
	return patcher.CheckTranslation(ctx, client, repo, "")
}
func (m Model) startSyncModPatch() (tea.Model, tea.Cmd) {
	if !m.canStartTask() {
		return m, nil
	}
	if strings.TrimSpace(m.cfg.ModPatchRepo) == "" {
		m.appendLog("warn", "Mod/Config 补丁源已停用，请在设置中启用")
		return m, nil
	}
	return m.preparePatch("modpatch")
}
func (m Model) startUpdateAll() (tea.Model, tea.Cmd) {
	if !m.canStartTask() {
		return m, nil
	}
	if strings.TrimSpace(m.cfg.ModPatchRepo) == "" {
		return m.startInstallTranslation()
	}
	return m.preparePatch("all")
}
func (m Model) preparePatch(kind string) (tea.Model, tea.Cmd) {
	cfg, pState, gameDir := m.cfg, m.proxyState, m.confirmedDir.CleanedPath
	return m.launchTask(kind, "prepare", "准备 Mod/Config 补丁（尚未安装）", func(ctx context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error) {
		client := netclient.NewHTTPClient(pState, 20*time.Second)
		defer client.CloseIdleConnections()
		check, err := patcher.CheckModPatch(ctx, client, cfg.ModPatchRepo, gameDir)
		if err != nil {
			return taskDoneMsg{}, err
		}
		if !check.Ready {
			return taskDoneMsg{}, errors.New(check.StatusNote)
		}
		prepared, err := patcher.PrepareModPatch(ctx, pState, cfg.DownloadThreads, check, gameDir)
		return taskDoneMsg{prepared: prepared}, err
	})
}
func (m Model) applyPrepared(deletePaths, ignorePaths []string) (tea.Model, tea.Cmd) {
	prepared, kind, cfg, pState := m.prepared, m.preparedTask, m.cfg, m.proxyState
	m.prepared = nil
	m.removalPaths = nil
	m.preparedTask = ""
	m.removalIgnore = nil
	m.screen = ScreenDashboard
	title := "应用 Mod/Config 补丁"
	if kind == "all" {
		title = "更新汉化并应用 Mod/Config 补丁"
	}
	return m.launchTask(kind, "apply", title, func(ctx context.Context, report func(patcher.StageProgress)) (res taskDoneMsg, err error) {
		defer func() { err = errors.Join(err, prepared.Close()) }()
		if err = ctx.Err(); err != nil {
			return res, err
		}
		if kind == "all" {
			check, tErr := freshTranslation(ctx, cfg.TranslationRepo, pState)
			if tErr != nil {
				return res, tErr
			}
			st, tErr := prepared.InstallTranslation(ctx, check, cfg.ExcludeRootDocs, report)
			res.transSt = &st
			res.transComplete = tErr == nil
			if tErr != nil {
				return res, tErr
			}
			// 汉化可能更新同一配置文件；只刷新安装目标，不改变已确认的清理范围。
			if err = patcher.RefreshPreparedAfterTranslation(ctx, prepared); err != nil {
				return res, err
			}
		}
		st, pErr := patcher.ApplyPreparedModPatch(ctx, prepared, deletePaths, ignorePaths, report)
		res.modSt = &st
		return res, pErr
	})
}

func (m Model) launchTask(kind, phase, title string, work func(context.Context, func(patcher.StageProgress)) (taskDoneMsg, error)) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	progCh, doneCh := make(chan patcher.StageProgress, 1), make(chan taskDoneMsg, 1)
	m.taskGeneration++
	generation := m.taskGeneration
	m.busy = true
	m.busyTitle = title
	m.cancelTask = cancel
	m.cancelRequested = false
	m.taskPhase = phase
	m.progressCh, m.doneCh = progCh, doneCh
	m.curProgress = patcher.StageProgress{Stage: m.taskPhase, Description: title, Threads: m.cfg.DownloadThreads}
	m.appendLog("info", "开始执行: "+title)
	go func() {
		defer cancel()
		report := func(p patcher.StageProgress) {
			// 界面绘制慢时保留最近的进度，不能让下载采样挤掉备份和验证阶段。
			select {
			case <-progCh:
			default:
			}
			select {
			case progCh <- p:
			default:
			}
		}
		res, err := work(ctx, report)
		res.generation, res.taskKind, res.err = generation, kind, err
		doneCh <- res
		close(progCh)
	}()
	return m, waitTaskEvent(generation, progCh, doneCh)
}
func waitTaskEvent(generation uint64, progCh <-chan patcher.StageProgress, doneCh <-chan taskDoneMsg) tea.Cmd {
	return func() tea.Msg {
		if p, ok := <-progCh; ok {
			return taskProgressMsg{generation: generation, progress: p}
		}
		return <-doneCh
	}
}

func (m *Model) refreshAppUpdate() tea.Cmd {
	m.updateGeneration++
	m.updateLoading = true
	return m.cmdCheckAppUpdate()
}
func (m *Model) refreshProbe() tea.Cmd {
	m.probeGeneration++
	m.probeLoading = true
	m.probeResult = nil
	return m.cmdProbeProxy()
}
func (m *Model) refreshRemote() tea.Cmd {
	m.remoteGeneration++
	m.transCheck = nil
	m.transErr = ""
	m.modPatchErr = ""
	m.modPatchCheck = patcher.ModPatchCheck{}
	if !m.confirmedDir.Valid {
		m.checkingRemote = false
		return nil
	}
	m.checkingRemote = true
	return m.cmdCheckRemotePatches()
}
func (m Model) cmdCheckAppUpdate() tea.Cmd {
	pState, repo, generation := m.proxyState, m.cfg.AppRepo, m.updateGeneration
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		client := netclient.NewHTTPClient(pState, 10*time.Second)
		defer client.CloseIdleConnections()
		res, err := version.CheckRemote(ctx, client, repo, "main")
		return appUpdateCheckMsg{generation: generation, result: res, err: err}
	}
}
func (m Model) cmdProbeProxy() tea.Cmd {
	pState, generation := m.proxyState, m.probeGeneration
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return proxyProbeMsg{generation: generation, probe: netclient.ProbeGitHub(ctx, pState)}
	}
}
func (m Model) cmdCheckRemotePatches() tea.Cmd {
	pState, transRepo, modRepo, gameDir, generation := m.proxyState, m.cfg.TranslationRepo, m.cfg.ModPatchRepo, m.confirmedDir.CleanedPath, m.remoteGeneration
	return func() tea.Msg {
		client := netclient.NewHTTPClient(pState, 15*time.Second)
		defer client.CloseIdleConnections()
		transCtx, cancelTranslation := context.WithTimeout(context.Background(), 30*time.Second)
		tCheck, tErr := patcher.CheckTranslation(transCtx, client, transRepo, gameDir)
		cancelTranslation()
		patchCtx, cancelPatch := context.WithTimeout(context.Background(), 30*time.Second)
		mCheck, mErr := patcher.CheckModPatch(patchCtx, client, modRepo, gameDir)
		cancelPatch()
		return remotePatchCheckMsg{generation: generation, translation: &tCheck, translationErr: tErr, modPatch: mCheck, modPatchErr: mErr}
	}
}
func cmdOpenBrowser(targetURL string) tea.Cmd {
	return func() tea.Msg {
		if err := version.ValidateReleaseURL(targetURL); err != nil {
			return browserOpenedMsg{url: targetURL, err: err}
		}
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
		case "darwin":
			cmd = exec.Command("open", targetURL)
		default:
			cmd = exec.Command("xdg-open", targetURL)
		}
		return browserOpenedMsg{url: targetURL, err: cmd.Run()}
	}
}
