package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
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
)

const dashboardMenuCount = 6

// Update 处理所有键盘事件、窗口尺寸变化与后台异步任务消息。
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		cardInner := m.cardWidth() - 8
		if cardInner < 36 {
			cardInner = 36
		}
		m.dirInput.Width = cardInner - 4
		m.progressBar.Width = cardInner
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case appUpdateCheckMsg:
		m.updateLoading = false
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
			m.prevScreen = m.screen
			m.screen = ScreenForceUpdate
			m.appendLog("err", fmt.Sprintf("检测到强制升级版本 v%s（最低要求 v%s），请先升级客户端", res.Manifest.LatestVersion, res.Manifest.ForceVersion))
		case version.UpdatePrompt:
			if m.screen != ScreenForceUpdate {
				m.prevScreen = m.screen
				m.screen = ScreenUpdateModal
			}
			m.appendLog("warn", fmt.Sprintf("发现重要推荐更新 v%s", res.Manifest.LatestVersion))
		case version.UpdateOptional:
			m.appendLog("info", fmt.Sprintf("发现可用新版本 v%s（按 [u] 查看更新详情）", res.Manifest.LatestVersion))
		default:
			if res.Unpublished {
				m.appendLog("info", fmt.Sprintf("客户端版本 v%s（远端 version.json 待首次发布）", version.Version))
			}
		}
		return m, nil

	case proxyProbeMsg:
		m.probeLoading = false
		p := msg.probe
		m.probeResult = &p
		if !p.Reachable {
			m.appendLog("warn", fmt.Sprintf("GitHub 连通性探测异常 (%s)，请检查代理或网络设置", p.ErrMessage))
		}
		return m, nil

	case remotePatchCheckMsg:
		m.checkingRemote = false
		if msg.translationErr != nil {
			m.transCheck = nil
			m.transErr = msg.translationErr.Error()
			m.appendLog("err", "获取汉化包版本失败: "+msg.translationErr.Error())
		} else {
			m.transErr = ""
			m.transCheck = msg.translation
		}
		m.modPatchCheck = msg.modPatch
		return m, nil

	case taskProgressMsg:
		m.curProgress = msg.progress
		if m.busy && m.progressCh != nil && m.doneCh != nil {
			return m, waitTaskEvent(m.progressCh, m.doneCh)
		}
		return m, nil

	case taskDoneMsg:
		m.busy = false
		m.cancelTask = nil
		m.progressCh = nil
		m.doneCh = nil

		if msg.err != nil {
			if msg.transSt != nil {
				m.appendLog("ok", "汉化包已更新，但后续补丁同步未完成")
			}
			if s := msg.modSt; s != nil && s.Added+s.Updated+s.Removed+s.LegacyRemoved > 0 {
				m.appendLog("warn", fmt.Sprintf("Mod/Config 已应用部分变更：新增 %d，更新 %d，清理受管 Mod %d，接管旧 Mod %d", s.Added, s.Updated, s.Removed, s.LegacyRemoved))
			}
			if errors.Is(msg.err, context.Canceled) {
				m.appendLog("warn", "已取消当前任务")
			} else {
				m.appendLog("err", "任务执行失败: "+msg.err.Error())
			}
			return m, nil
		}

		if msg.transSt != nil {
			s := msg.transSt
			m.appendLog("ok", fmt.Sprintf(
				"汉化包更新完成：新增 %d，覆盖更新 %d，未变跳过 %d，过滤说明 %d",
				s.Added, s.Updated, s.Unchanged, s.Skipped,
			))
		}
		if msg.modSt != nil {
			s := msg.modSt
			m.appendLog("ok", fmt.Sprintf(
				"Mod/Config 同步完成：新增 %d，更新 %d，跳过 %d，清理受管 Mod %d，接管旧 Mod %d",
				s.Added, s.Updated, s.Unchanged, s.Removed, s.LegacyRemoved,
			))
		}
		return m, m.cmdCheckRemotePatches()

	case browserOpenedMsg:
		if msg.err != nil {
			m.appendLog("warn", fmt.Sprintf("自动唤起浏览器失败，请手动访问: %s", msg.url))
		} else {
			m.appendLog("info", fmt.Sprintf("已在系统浏览器打开: %s", msg.url))
		}
		return m, nil

	case tea.KeyMsg:
		// Ctrl+C 始终优雅取消后台任务并退出
		if msg.String() == "ctrl+c" {
			if m.cancelTask != nil {
				m.cancelTask()
			}
			return m, tea.Quit
		}

		switch m.screen {
		case ScreenForceUpdate:
			return m.updateForceScreen(msg)
		case ScreenUpdateModal:
			return m.updateModalScreen(msg)
		case ScreenLegacyMods:
			return m.updateLegacyModsScreen(msg)
		case ScreenGameDir:
			return m.updateGameDirScreen(msg)
		case ScreenSettings:
			return m.updateSettingsScreen(msg)
		default:
			return m.updateDashboardScreen(msg)
		}
	}

	return m, nil
}

func (m Model) updateForceScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "esc":
		return m, tea.Quit
	case "enter", "o":
		if m.updateResult != nil && m.updateResult.Manifest.ReleaseURL != "" {
			return m, cmdOpenBrowser(m.updateResult.Manifest.ReleaseURL)
		}
	case "r":
		m.updateLoading = true
		return m, m.cmdCheckAppUpdate()
	}
	return m, nil
}

func (m Model) updateModalScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "enter", " ":
		target := m.prevScreen
		if target == ScreenUpdateModal || target == ScreenForceUpdate {
			target = ScreenDashboard
			if !m.dirValidation.Valid {
				target = ScreenGameDir
			}
		}
		m.screen = target
		return m, nil
	case "o":
		if m.updateResult != nil && m.updateResult.Manifest.ReleaseURL != "" {
			return m, cmdOpenBrowser(m.updateResult.Manifest.ReleaseURL)
		}
	case "q":
		return m, tea.Quit
	}
	return m, nil
}

func (m *Model) prepareLegacyMods(kind string, approved []string) bool {
	names, err := patcher.DetectLegacyMods(m.dirValidation.CleanedPath)
	if err != nil {
		m.appendLog("err", "检查手动安装的附属 Mod 失败: "+err.Error())
		return false
	}
	for _, name := range names {
		if !slices.Contains(approved, name) {
			m.legacyMods = names
			m.legacyTask = kind
			m.legacyScroll = 0
			m.legacyContinue = false
			m.screen = ScreenLegacyMods
			return false
		}
	}
	return true
}

func (m Model) updateLegacyModsScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up":
		m.legacyScroll--
	case "down":
		m.legacyScroll++
	case "pgup":
		m.legacyScroll -= m.legacyPageSize()
	case "pgdown":
		m.legacyScroll += m.legacyPageSize()
	case "home":
		m.legacyScroll = 0
	case "end":
		m.legacyScroll = len(m.legacyMods)
	case "left", "right", "tab", "shift+tab":
		m.legacyContinue = !m.legacyContinue
	case "y", "Y":
		m.legacyContinue = true
		return m.finishLegacyConfirmation()
	case "n", "N", "esc":
		m.legacyContinue = false
		return m.finishLegacyConfirmation()
	case "enter":
		return m.finishLegacyConfirmation()
	}
	m.legacyScroll = max(0, min(m.legacyScroll, len(m.legacyMods)-m.legacyPageSize()))
	return m, nil
}

func (m Model) finishLegacyConfirmation() (tea.Model, tea.Cmd) {
	names, kind, proceed := m.legacyMods, m.legacyTask, m.legacyContinue
	m.legacyMods = nil
	m.legacyTask = ""
	m.legacyScroll = 0
	m.legacyContinue = false
	m.screen = ScreenDashboard
	if !proceed {
		m.appendLog("info", "已取消本次更新，保留手动安装的附属 Mod")
		return m, nil
	}
	if kind == "all" {
		return m.startUpdateAll(names)
	}
	return m.startSyncModPatch(names)
}

func (m Model) updateGameDirScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		// 仅当已有合法游戏目录时允许按 Esc 返回主控台
		res := gamedir.Validate(m.cfg.GameDir)
		if res.Valid {
			m.dirValidation = res
			m.dirInput.SetValue(res.CleanedPath)
			m.dirInput.Blur()
			m.screen = ScreenDashboard
		}
		return m, nil

	case "tab":
		// 一键采纳版本隔离或内层 .minecraft 建议目录
		if len(m.dirValidation.Suggestions) > 0 {
			sug := m.dirValidation.Suggestions[0]
			m.dirInput.SetValue(sug)
			m.dirInput.CursorEnd()
			m.dirValidation = gamedir.Validate(sug)
			return m, nil
		}
		if len(m.dirCandidates) > 0 {
			m.dirCursor = (m.dirCursor + 1) % len(m.dirCandidates)
			cand := m.dirCandidates[m.dirCursor]
			m.dirInput.SetValue(cand)
			m.dirInput.CursorEnd()
			m.dirValidation = gamedir.Validate(cand)
			return m, nil
		}

	case "up":
		if len(m.dirCandidates) > 0 {
			m.dirCursor--
			if m.dirCursor < 0 {
				m.dirCursor = len(m.dirCandidates) - 1
			}
			cand := m.dirCandidates[m.dirCursor]
			m.dirInput.SetValue(cand)
			m.dirInput.CursorEnd()
			m.dirValidation = gamedir.Validate(cand)
			return m, nil
		}

	case "down":
		if len(m.dirCandidates) > 0 {
			m.dirCursor = (m.dirCursor + 1) % len(m.dirCandidates)
			cand := m.dirCandidates[m.dirCursor]
			m.dirInput.SetValue(cand)
			m.dirInput.CursorEnd()
			m.dirValidation = gamedir.Validate(cand)
			return m, nil
		}

	case "enter":
		val := gamedir.Validate(m.dirInput.Value())
		m.dirValidation = val
		if !val.Valid {
			if len(val.Suggestions) > 0 {
				m.appendLog("warn", "当前选中的是外层目录，请按 [Tab] 定位到具体的版本隔离或 .minecraft 实例")
			} else {
				m.appendLog("err", val.Summary)
			}
			return m, nil
		}

		m.cfg.SetGameDir(val.CleanedPath)
		if err := m.cfg.Save(m.cfgPath); err != nil {
			m.appendLog("warn", "保存配置文件失败: "+err.Error())
		}
		m.dirCandidates = buildDirCandidates(m.cfg.RecentGameDirs)
		m.dirInput.Blur()
		m.screen = ScreenDashboard
		m.appendLog("ok", "已确认 GTNH 游戏目录: "+val.CleanedPath)
		return m, m.cmdCheckRemotePatches()
	}

	var cmd tea.Cmd
	prevVal := m.dirInput.Value()
	m.dirInput, cmd = m.dirInput.Update(msg)
	if m.dirInput.Value() != prevVal {
		m.dirValidation = gamedir.Validate(m.dirInput.Value())
	}
	return m, cmd
}

func (m Model) updateSettingsScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// 当光标在文本输入框上时，优先只拦截导航键与保存/退出键
	inTextField := m.settingField == 1 || m.settingField == 4

	switch msg.String() {
	case "esc":
		m.customProxyInput.Blur()
		m.modRepoInput.Blur()
		m.screen = ScreenDashboard
		return m, nil

	case "up", "shift+tab":
		m.settingField--
		if m.settingField < 0 {
			m.settingField = 4
		}
		m.syncSettingsFocus()
		return m, nil

	case "down", "tab":
		m.settingField = (m.settingField + 1) % 5
		m.syncSettingsFocus()
		return m, nil

	case "left":
		if !inTextField {
			m.adjustSettingOption(-1)
			return m, nil
		}

	case "right", " ":
		if !inTextField {
			m.adjustSettingOption(1)
			return m, nil
		}

	case "enter", "ctrl+s":
		// 校验自定义代理合法性
		if m.editProxyMode == config.ProxyModeCustom {
			norm, err := proxy.NormalizeProxyURL(m.customProxyInput.Value())
			if err != nil {
				m.appendLog("err", "自定义代理地址格式有误: "+err.Error())
				return m, nil
			}
			m.customProxyInput.SetValue(norm)
		}

		m.cfg.ProxyMode = m.editProxyMode
		m.cfg.CustomProxyURL = strings.TrimSpace(m.customProxyInput.Value())
		m.cfg.DownloadThreads = m.editThreads
		m.cfg.ExcludeRootDocs = m.editExcludeDocs
		m.cfg.ModPatchRepo = strings.Trim(strings.TrimSpace(m.modRepoInput.Value()), "/")
		_ = m.cfg.Save(m.cfgPath)

		m.proxyState = proxy.Resolve(m.cfg.ProxyMode, m.cfg.CustomProxyURL)
		m.probeLoading = true
		m.probeResult = nil
		m.customProxyInput.Blur()
		m.modRepoInput.Blur()
		m.screen = ScreenDashboard

		if m.proxyState.UsingProxy {
			m.appendLog("ok", fmt.Sprintf("设置已保存：当前使用代理 %s (%d 线程)", m.proxyState.DisplayAddr(), m.cfg.DownloadThreads))
		} else {
			m.appendLog("warn", fmt.Sprintf("设置已保存：当前为直连模式（未使用代理，%d 线程）", m.cfg.DownloadThreads))
		}

		return m, tea.Batch(m.cmdProbeProxy(), m.cmdCheckRemotePatches())
	}

	if m.settingField == 1 {
		var cmd tea.Cmd
		m.customProxyInput, cmd = m.customProxyInput.Update(msg)
		return m, cmd
	}
	if m.settingField == 4 {
		var cmd tea.Cmd
		m.modRepoInput, cmd = m.modRepoInput.Update(msg)
		return m, cmd
	}
	return m, nil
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
	// 运行任务期间仅响应 Esc 取消任务或 Ctrl+C 退出
	if m.busy {
		if msg.String() == "esc" && m.cancelTask != nil {
			m.cancelTask()
		}
		return m, nil
	}

	switch msg.String() {
	case "q":
		return m, tea.Quit

	case "up", "k":
		m.menuCursor--
		if m.menuCursor < 0 {
			m.menuCursor = dashboardMenuCount - 1
		}
		return m, nil

	case "down", "j":
		m.menuCursor = (m.menuCursor + 1) % dashboardMenuCount
		return m, nil

	case "1":
		m.menuCursor = 0
		return m.triggerDashboardAction(0)
	case "2":
		m.menuCursor = 1
		return m.triggerDashboardAction(1)
	case "3":
		m.menuCursor = 2
		return m.triggerDashboardAction(2)
	case "d":
		m.menuCursor = 3
		return m.openGameDirScreen(), nil
	case "s", "p":
		m.menuCursor = 4
		return m.openSettingsScreen(), nil
	case "r":
		m.menuCursor = 5
		return m.triggerDashboardAction(5)
	case "u":
		if m.updateResult != nil {
			m.prevScreen = ScreenDashboard
			m.screen = ScreenUpdateModal
			return m, nil
		}
		m.updateLoading = true
		return m, m.cmdCheckAppUpdate()

	case "enter", " ":
		return m.triggerDashboardAction(m.menuCursor)
	}

	return m, nil
}

func (m Model) openGameDirScreen() Model {
	m.screen = ScreenGameDir
	m.dirCandidates = buildDirCandidates(m.cfg.RecentGameDirs)
	m.dirInput.SetValue(m.cfg.GameDir)
	m.dirInput.CursorEnd()
	m.dirInput.Focus()
	m.dirValidation = gamedir.Validate(m.cfg.GameDir)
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
		return m.startInstallTranslation()
	case 1:
		return m.startSyncModPatch(nil)
	case 2:
		return m.startUpdateAll(nil)
	case 3:
		return m.openGameDirScreen(), nil
	case 4:
		return m.openSettingsScreen(), nil
	case 5:
		m.proxyState = proxy.Resolve(m.cfg.ProxyMode, m.cfg.CustomProxyURL)
		m.probeLoading = true
		m.updateLoading = true
		m.appendLog("info", "正在刷新代理状态、客户端版本与远端补丁仓库...")
		return m, tea.Batch(m.cmdProbeProxy(), m.cmdCheckAppUpdate(), m.cmdCheckRemotePatches())
	}
	return m, nil
}

func (m Model) startInstallTranslation() (tea.Model, tea.Cmd) {
	if !m.dirValidation.Valid {
		return m.openGameDirScreen(), nil
	}
	repo := m.cfg.TranslationRepo
	gameDir := m.dirValidation.CleanedPath
	pState := m.proxyState
	threads := m.cfg.DownloadThreads
	excludeDocs := m.cfg.ExcludeRootDocs
	cachedCheck := m.transCheck

	return m.launchTask("translation", "更新 GTNH 汉化包", func(ctx context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error) {
		var chk patcher.TranslationCheck
		if cachedCheck != nil {
			chk = *cachedCheck
		} else {
			client := netclient.NewHTTPClient(pState, 20*time.Second)
			var err error
			chk, err = patcher.CheckTranslation(ctx, client, repo, gameDir)
			if err != nil {
				return taskDoneMsg{}, err
			}
		}
		st, err := patcher.InstallTranslation(ctx, pState, threads, chk, gameDir, excludeDocs, report)
		if err != nil {
			return taskDoneMsg{}, err
		}
		return taskDoneMsg{taskKind: "translation", transSt: &st}, nil
	})
}

func (m Model) startSyncModPatch(approvedLegacy []string) (tea.Model, tea.Cmd) {
	if !m.dirValidation.Valid {
		return m.openGameDirScreen(), nil
	}
	if strings.TrimSpace(m.cfg.ModPatchRepo) == "" {
		m.appendLog("warn", "Mod/Config 补丁源已停用，可在 [设置] 中填入 GTNH-UCN/GTNH2026-Patch 启用")
		return m, nil
	}
	if !m.prepareLegacyMods("modpatch", approvedLegacy) {
		return m, nil
	}
	repo := m.cfg.ModPatchRepo
	gameDir := m.dirValidation.CleanedPath
	pState := m.proxyState
	threads := m.cfg.DownloadThreads
	excludeDocs := m.cfg.ExcludeRootDocs

	return m.launchTask("modpatch", "同步 __yagp__ 后缀模组与配置补丁", func(ctx context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error) {
		client := netclient.NewHTTPClient(pState, 20*time.Second)
		chk := patcher.CheckModPatch(ctx, client, repo, gameDir)
		if !chk.Ready {
			return taskDoneMsg{}, errors.New(chk.StatusNote)
		}
		st, err := patcher.SyncModPatch(ctx, pState, threads, chk, gameDir, excludeDocs, approvedLegacy, report)
		return taskDoneMsg{taskKind: "modpatch", modSt: &st}, err
	})
}

func (m Model) startUpdateAll(approvedLegacy []string) (tea.Model, tea.Cmd) {
	if !m.dirValidation.Valid {
		return m.openGameDirScreen(), nil
	}
	if strings.TrimSpace(m.cfg.ModPatchRepo) != "" && !m.prepareLegacyMods("all", approvedLegacy) {
		return m, nil
	}
	transRepo := m.cfg.TranslationRepo
	modRepo := strings.TrimSpace(m.cfg.ModPatchRepo)
	gameDir := m.dirValidation.CleanedPath
	pState := m.proxyState
	threads := m.cfg.DownloadThreads
	excludeDocs := m.cfg.ExcludeRootDocs
	cachedTrans := m.transCheck

	return m.launchTask("all", "一键全量检查并更新补丁", func(ctx context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error) {
		client := netclient.NewHTTPClient(pState, 20*time.Second)
		var chk patcher.TranslationCheck
		if cachedTrans != nil {
			chk = *cachedTrans
		} else {
			var err error
			chk, err = patcher.CheckTranslation(ctx, client, transRepo, gameDir)
			if err != nil {
				return taskDoneMsg{}, err
			}
		}
		tStats, err := patcher.InstallTranslation(ctx, pState, threads, chk, gameDir, excludeDocs, report)
		if err != nil {
			return taskDoneMsg{}, err
		}

		res := taskDoneMsg{taskKind: "all", transSt: &tStats}
		if modRepo != "" {
			mChk := patcher.CheckModPatch(ctx, client, modRepo, gameDir)
			if mChk.Ready {
				mStats, merr := patcher.SyncModPatch(ctx, pState, threads, mChk, gameDir, excludeDocs, approvedLegacy, report)
				res.modSt = &mStats
				if merr != nil {
					return res, merr
				}
			} else {
				return res, errors.New(mChk.StatusNote)
			}
		}
		return res, nil
	})
}

func (m Model) launchTask(
	kind, title string,
	work func(ctx context.Context, report func(patcher.StageProgress)) (taskDoneMsg, error),
) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	progCh := make(chan patcher.StageProgress, 16)
	doneCh := make(chan taskDoneMsg, 1)

	m.busy = true
	m.busyTitle = title
	m.curProgress = patcher.StageProgress{
		Stage:       "prepare",
		Description: "正在初始化任务...",
		Percent:     0,
		Threads:     m.cfg.DownloadThreads,
	}
	m.cancelTask = cancel
	m.progressCh = progCh
	m.doneCh = doneCh
	m.appendLog("info", "开始执行: "+title)

	go func() {
		defer cancel()
		report := func(p patcher.StageProgress) {
			select {
			case progCh <- p:
			default:
			}
		}
		res, err := work(ctx, report)
		if err != nil {
			res.taskKind = kind
			res.err = err
		}
		doneCh <- res
		close(progCh)
	}()

	return m, waitTaskEvent(progCh, doneCh)
}

func waitTaskEvent(progCh <-chan patcher.StageProgress, doneCh <-chan taskDoneMsg) tea.Cmd {
	return func() tea.Msg {
		if p, ok := <-progCh; ok {
			return taskProgressMsg{progress: p}
		}
		return <-doneCh
	}
}

func (m Model) cmdCheckAppUpdate() tea.Cmd {
	pState := m.proxyState
	repo := m.cfg.AppRepo
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		client := netclient.NewHTTPClient(pState, 10*time.Second)
		res, err := version.CheckRemote(ctx, client, repo, "main")
		return appUpdateCheckMsg{result: res, err: err}
	}
}

func (m Model) cmdProbeProxy() tea.Cmd {
	pState := m.proxyState
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		probe := netclient.ProbeGitHub(ctx, pState)
		return proxyProbeMsg{probe: probe}
	}
}

func (m *Model) cmdCheckRemotePatches() tea.Cmd {
	m.checkingRemote = true
	pState := m.proxyState
	transRepo := m.cfg.TranslationRepo
	modRepo := m.cfg.ModPatchRepo
	gameDir := m.dirValidation.CleanedPath

	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		client := netclient.NewHTTPClient(pState, 15*time.Second)

		var tPtr *patcher.TranslationCheck
		tChk, tErr := patcher.CheckTranslation(ctx, client, transRepo, gameDir)
		if tErr == nil {
			tPtr = &tChk
		}
		mChk := patcher.CheckModPatch(ctx, client, modRepo, gameDir)
		return remotePatchCheckMsg{
			translation:    tPtr,
			translationErr: tErr,
			modPatch:       mChk,
		}
	}
}

func cmdOpenBrowser(targetURL string) tea.Cmd {
	return func() tea.Msg {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
		case "darwin":
			cmd = exec.Command("open", targetURL)
		default:
			cmd = exec.Command("xdg-open", targetURL)
		}
		err := cmd.Start()
		return browserOpenedMsg{url: targetURL, err: err}
	}
}
