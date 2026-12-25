package tui

import (
	"fmt"
	"strings"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// View 渲染完整终端视图。
func (m Model) View() string {
	if m.screen == ScreenLogs {
		return m.renderFullLogs()
	}
	if m.screen == ScreenModRemoval && m.windowTooSmall() {
		return m.renderSmallWindow()
	}
	if m.width < 60 || m.height < 20 {
		return m.renderNarrowWindow()
	}
	return m.renderMainContent()
}

// 仅删除确认页需要保证名单完整可见；普通页面空间不足不应禁用操作。
func (m Model) windowTooSmall() bool {
	if m.screen != ScreenModRemoval {
		return false
	}
	if m.width < 60 || m.height < 20 {
		return true
	}
	content := m.renderMainContent()
	return lipgloss.Width(content) > m.width || lipgloss.Height(content) > m.height
}

func (m Model) renderMainContent() string {
	w := m.cardWidth()
	sections := []string{m.renderHeader(w)}
	if !m.proxyState.UsingProxy {
		sections = append(sections, m.renderDirectBanner(w))
	}
	var body string
	switch m.screen {
	case ScreenForceUpdate:
		body = m.renderForceUpdate(w)
	case ScreenUpdateModal:
		body = m.renderUpdateModal(w)
	case ScreenModRemoval:
		body = m.renderModRemoval(w)
	case ScreenGameDir:
		body = m.renderGameDirWizard(w)
	case ScreenSettings:
		body = m.renderSettings(w)
	default:
		body = m.renderDashboard(w)
	}
	sections = append(sections, body)
	if m.screen != ScreenModRemoval {
		remaining := m.availableBodyHeight() - lipgloss.Height(body)
		if logs := m.renderLogs(w, remaining); logs != "" {
			sections = append(sections, logs)
		}
	}
	sections = append(sections, m.renderFooter())
	return m.styles.AppFrame.Render(lipgloss.JoinVertical(lipgloss.Left, sections...))
}

func (m Model) renderDirectBanner(width int) string {
	hint := "连接失败时请按 [s] 设置代理"
	if m.screen == ScreenGameDir {
		hint = "确认游戏目录后，可在主界面设置代理"
	} else if m.screen == ScreenSettings {
		hint = "可在本页选择代理模式"
	}
	return m.styles.DirectBanner.Width(width - 2).Render(ansi.Truncate("! 当前处于直连模式（未使用代理） · "+hint, max(1, width-4), "…"))
}

// 根据实际顶栏与页脚高度分配卡片空间，详情和日志各自在剩余空间内收缩。
func (m Model) availableBodyHeight() int {
	width := m.cardWidth()
	used := m.styles.AppFrame.GetVerticalFrameSize() + lipgloss.Height(m.renderHeader(width)) + lipgloss.Height(m.renderFooter())
	if !m.proxyState.UsingProxy {
		used += lipgloss.Height(m.renderDirectBanner(width))
	}
	return max(0, m.height-used)
}

func (m Model) renderSmallWindow() string {
	lines := []string{"YAGP · 请放大终端窗口以审阅完整删除名单", "Esc 取消 · Ctrl+C 清理后退出"}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], max(1, m.width), "…")
	}
	return strings.Join(lines[:min(len(lines), max(1, m.height))], "\n")
}

// 很小的窗口保留当前输入和返回键，放大后恢复完整卡片布局。
func (m Model) renderNarrowWindow() string {
	lines := []string{"YAGP"}
	switch m.screen {
	case ScreenGameDir:
		lines = append(lines, "游戏目录", m.dirInput.View(), "Enter 确认 · Esc 返回")
	case ScreenSettings:
		lines = append(lines, "代理与补丁设置")
		switch m.settingField {
		case 0:
			lines = append(lines, "代理模式: "+string(m.editProxyMode))
		case 1:
			lines = append(lines, m.customProxyInput.View())
		case 2:
			lines = append(lines, fmt.Sprintf("下载并发: %d", m.editThreads))
		case 3:
			lines = append(lines, "过滤说明文档: "+boolCN(m.editExcludeDocs))
		case 4:
			lines = append(lines, m.modRepoInput.View())
		}
		lines = append(lines, "Enter 保存 · Esc 返回")
	case ScreenForceUpdate:
		lines = append(lines, "需要升级客户端", "o 下载 · r 重试 · q 退出")
	case ScreenUpdateModal:
		lines = append(lines, "客户端版本信息")
		if note := m.versionNotice(); note != "" {
			lines = append(lines, note)
		}
		if m.hasDownloadPage() {
			lines = append(lines, "o 下载 · Esc 返回")
		} else {
			lines = append(lines, "Esc 返回")
		}
	default:
		lines = append(lines, "目标实例", m.confirmedDir.CleanedPath)
		if m.busy {
			lines = append(lines, m.busyTitle, m.curProgress.Description, "Esc 取消 · Ctrl+C 退出")
		} else {
			lines = append(lines, "1 全部 · 2 汉化 · 3 补丁", "d 目录 · s 设置 · q 退出")
		}
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], max(1, m.width), "…")
	}
	return strings.Join(lines[:min(len(lines), max(1, m.height))], "\n")
}

func (m Model) cardWidth() int {
	w := m.width - 4
	if w < 1 {
		w = 1
	}
	if w > 104 {
		w = 104
	}
	return w
}

func (m Model) renderHeader(width int) string {
	leftParts := []string{
		m.styles.BrandBadge.Render("YAGP"),
		m.styles.TitleText.Render("Yet Another GTNH Patcher"),
		m.styles.VersionText.Render("v" + version.Version),
	}
	if m.updateLoading {
		leftParts = append(leftParts, m.styles.Muted.Render(m.spinner.View()+" 检查更新"))
	} else if m.updateErr != "" {
		leftParts = append(leftParts, m.styles.WarnText.Render("版本检查失败"))
	} else if m.updateResult != nil && m.updateResult.Level != version.UpdateNone {
		leftParts = append(leftParts, m.styles.UpdatePill.Render("↑ 新版 v"+m.updateResult.Manifest.LatestVersion))
	}
	left := strings.Join(leftParts, " ")

	var right string
	if m.proxyState.UsingProxy {
		detail := m.proxyState.DisplayAddr()
		if m.probeLoading {
			detail += " · 探测中"
		} else if m.probeResult != nil {
			if m.probeResult.Reachable {
				detail += fmt.Sprintf(" · %dms", m.probeResult.Latency.Milliseconds())
			} else {
				detail += " · 连接异常"
			}
		}
		right = m.styles.ProxyConnected.Render("● 代理已连接 " + detail)
	} else {
		detail := "▲ 直连模式（未使用代理）"
		if !m.probeLoading && m.probeResult != nil && m.probeResult.Reachable {
			detail = fmt.Sprintf("▲ 直连模式（未使用代理 · %dms）", m.probeResult.Latency.Milliseconds())
		}
		right = m.styles.ProxyDirectRed.Render(detail)
	}

	// 代理主机名和版本标签可能很长；顶栏不能锁住进入设置的操作。
	left = ansi.Truncate(left, width, "…")
	right = ansi.Truncate(right, width, "…")
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left + "\n" + right
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m Model) renderDashboard(width int) string {
	inner := width - 6
	dirStatus := m.styles.BadgeOK.Render("✓ 已验证")
	if m.confirmedDir.Kind == gamedir.KindMinecraftModded {
		dirStatus = m.styles.BadgePending.Render("● 通用整合包结构")
	}
	layout := ""
	if m.confirmedDir.LayoutLabel != "" {
		layout = "  " + m.styles.Muted.Render("["+m.confirmedDir.LayoutLabel+"]")
	}
	instBody := m.styles.SectionTitle.Render("目标实例 · GTNH") + "  " + dirStatus + layout + "\n" +
		m.styles.Label.Render("游戏路径: ") + m.styles.Value.Render(truncateMiddle(m.confirmedDir.CleanedPath, inner-10))
	instance := m.styles.Card.Width(width - 2).Render(instBody)

	transBadge, transSub := m.formatTranslationStatus()
	modBadge, modSub := m.formatModPatchStatus()
	items := []struct{ title, badge, desc string }{
		{"[1] 一键全部检查并更新", m.styles.Muted.Render(fmt.Sprintf("%d 线程并发", m.cfg.DownloadThreads)), "先准备 Mod/Config 补丁，再更新汉化并应用补丁"},
		{"[2] 更新 / 重装最新汉化包", transBadge, transSub},
		{"[3] 同步 Mod / Config 增量补丁", modBadge, modSub},
		{"[d] 切换 / 修改 .minecraft 游戏目录", "", "支持标准 .minecraft、Prism/MultiMC 与 PCL2/HMCL 隔离实例"},
		{"[s] 网络代理、下载并发与仓库源设置", m.styles.Muted.Render(m.proxyState.Source), fmt.Sprintf("并发线程: %d  |  过滤说明文档: %s", m.cfg.DownloadThreads, boolCN(m.cfg.ExcludeRootDocs))},
		{"[r] 刷新远端版本与网络连通性状态", "", "重新检测客户端更新、汉化 Release 版本及 GitHub 延迟"},
	}
	// 优先保留当前菜单项的说明，再按菜单顺序补足；边框和标题始终保留。
	priority := []int{m.menuCursor}
	for i := range items {
		if i != m.menuCursor {
			priority = append(priority, i)
		}
	}
	budget := m.availableBodyHeight() - 4 // 为最近日志卡保留标题和一条记录。
	progress := ""
	if m.busy {
		progress = m.renderProgressCard(width)
		budget -= lipgloss.Height(progress)
	}
	for details := len(items); details >= 0; details-- {
		visible := make(map[int]bool, details)
		for _, i := range priority[:details] {
			visible[i] = true
		}
		lines := []string{m.styles.SectionTitle.Render("补丁管理与操作")}
		for i, item := range items {
			head := item.title
			if item.badge != "" {
				head += "  " + item.badge
			}
			style := m.styles.MenuItem
			if i == m.menuCursor {
				style = m.styles.MenuSelected
			}
			lines = append(lines, style.Render(ansi.Truncate(head, max(1, inner-2), "…")))
			if visible[i] {
				lines = append(lines, m.styles.MenuDesc.Render(truncateEnd(item.desc, inner-2)))
			}
		}
		menu := m.styles.CardFocused.Width(width - 2).Render(strings.Join(lines, "\n"))
		body := instance + "\n" + menu
		if lipgloss.Height(body) <= budget || details == 0 {
			if m.busy {
				if lipgloss.Height(body) > budget {
					return instance + "\n" + progress
				}
				body += "\n" + progress
			}
			return body
		}
	}
	return instance
}

func (m Model) renderProgressCard(width int) string {
	p := m.curProgress
	if m.cancelRequested || m.taskPhase == "cancel" {
		p.Description = "正在取消并清理，请稍候…"
	}
	pct := p.Percent
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}

	bar := m.progressBar.ViewAs(pct)
	statsLine := fmt.Sprintf("%5.1f%%", pct*100)
	if p.BytesTotal > 0 {
		statsLine += fmt.Sprintf("  ·  %s / %s", formatBytes(p.BytesDone), formatBytes(p.BytesTotal))
	}
	if p.BytesPerSec > 0 {
		statsLine += fmt.Sprintf("  ·  %s/s", formatBytes(int64(p.BytesPerSec)))
	}
	if p.Threads > 1 && (p.Stage == "download" || p.Stage == "sync") {
		statsLine += fmt.Sprintf("  ·  %d 线程并发", p.Threads)
	}

	body := strings.Join([]string{
		fmt.Sprintf("%s %s  %s", m.spinner.View(), m.styles.SectionTitle.Render(m.busyTitle), m.styles.Muted.Render("[Esc 取消]")),
		m.styles.Value.Render(truncateEnd(p.Description, width-8)),
		bar,
		m.styles.Label.Render(statsLine),
	}, "\n")

	return m.styles.CardFocused.Width(width - 2).Render(body)
}

func (m Model) renderGameDirWizard(width int) string {
	inner := width - 8
	var lines []string
	lines = append(lines, m.styles.SectionTitle.Render("指定 GTNH 游戏目录 (.minecraft)"))
	lines = append(lines, m.styles.Label.Render("输入游戏目录（可粘贴带引号路径）："))
	lines = append(lines, "")
	lines = append(lines, m.dirInput.View())
	lines = append(lines, "")

	// 实时合法性校验状态展示
	v := m.dirValidation
	switch {
	case m.dirPending:
		lines = append(lines, m.styles.Muted.Render("正在校验目录…"))
	case v.Valid && v.Kind == gamedir.KindGTNHVerified:
		lines = append(lines, m.styles.SuccessText.Render("✓ "+v.Summary))
	case v.Valid:
		lines = append(lines, m.styles.WarnText.Render("● "+v.Summary))
	case v.Kind == gamedir.KindLauncherOuter && len(v.Suggestions) > 0:
		lines = append(lines, m.styles.WarnText.Render("↪ "+v.Summary))
		lines = append(lines, m.styles.Value.Render("  推荐按 [Tab] 切换至: "+truncateMiddle(v.Suggestions[0], inner-22)))
	default:
		// 文件系统错误可能包含整条长路径；保留原因首尾，避免错误本身锁住输入。
		summary := strings.ReplaceAll(v.Summary, "\n", " ")
		lines = append(lines, m.styles.ErrorText.Render("✗ "+truncateMiddle(summary, inner-4)))
	}

	hint := "Enter 确认 · Tab/↑/↓ 选择候选"
	if m.confirmedDir.Valid {
		hint += " · Esc 返回"
	}
	spacious := true
	limit := min(4, len(m.dirCandidates))
	for {
		content := append([]string(nil), lines...)
		if limit > 0 {
			if spacious {
				content = append(content, "")
			}
			content = append(content, m.styles.Label.Render("候选实例（Tab / ↑ / ↓ 选择）："))
			start := max(0, m.dirCursor-limit+1)
			end := min(start+limit, len(m.dirCandidates))
			for i := start; i < end; i++ {
				prefix, style := "  ", m.styles.Muted
				if i == m.dirCursor {
					prefix, style = "▸ ", m.styles.Value
				}
				content = append(content, style.Render(prefix+truncateMiddle(m.dirCandidates[i], inner-4)))
			}
			content = append(content, m.styles.Muted.Render(fmt.Sprintf("显示 %d–%d / %d", start+1, end, len(m.dirCandidates))))
		}
		if spacious {
			content = append(content, "")
		}
		content = append(content, m.styles.Muted.Render(hint))
		card := m.styles.CardFocused.Width(width - 2).Render(strings.Join(content, "\n"))
		if lipgloss.Height(card) <= m.availableBodyHeight() || (!spacious && limit <= 1) {
			return card
		}
		if spacious {
			spacious = false
			withoutSpacing := make([]string, 0, len(lines))
			for _, line := range lines {
				if line != "" {
					withoutSpacing = append(withoutSpacing, line)
				}
			}
			lines = withoutSpacing
		} else {
			limit--
		}
	}
}

func (m Model) renderSettings(width int) string {
	var lines []string
	lines = append(lines, m.styles.SectionTitle.Render("网络代理、并发下载与补丁源设置"))
	lines = append(lines, "")

	modeLabel := map[config.ProxyMode]string{
		config.ProxyModeSystem: "◄ 跟随系统代理 ►",
		config.ProxyModeCustom: "◄ 手动指定代理地址 ►",
		config.ProxyModeDirect: "◄ 强制直连 ►",
	}[m.editProxyMode]

	rows := []struct {
		name string
		val  string
	}{
		{"代理连接策略 (←/→ 切换)", modeLabel},
		{"自定义代理地址 (http/socks5)", m.customProxyInput.View()},
		{"多线程下载并发数 (←/→ 调节)", fmt.Sprintf("◄ %d 线程 ►", m.editThreads)},
		{"过滤汉化包根目录说明文件 (空格切换)", fmt.Sprintf("◄ %s（过滤 看我.md、GTNH介绍.txt） ►", boolCN(m.editExcludeDocs))},
		{"Mod/Config 补丁仓库 (owner/repo)", m.modRepoInput.View()},
	}

	for i, r := range rows {
		title := r.name
		if i == m.settingField {
			lines = append(lines, m.styles.MenuSelected.Render(title))
		} else {
			lines = append(lines, m.styles.MenuItem.Render(title))
		}
		lines = append(lines, "   "+r.val)
	}

	lines = append(lines, "")
	lines = append(lines, m.styles.Muted.Render("↑/↓ 选择项 · Enter 保存 · Esc 取消"))
	return m.styles.CardFocused.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) removalIntro(width int) []string {
	inner := max(1, width-6)
	return []string{
		m.styles.SectionTitle.Render("选择清单外文件的处理方式"),
		ansi.Wrap("以下文件不在客户端清单中，默认删除；自装文件可选择忽略。", inner, ""),
		m.styles.WarnText.Render(ansi.Wrap("保留旧版可能造成重复 Mod；忽略不会跳过目标文件校验。", inner, "")),
		"目标: " + truncateMiddle(m.confirmedDir.CleanedPath, max(1, inner-6)),
	}
}

func (m Model) removalRow(index, width int) string {
	choices := "[删除]  忽略"
	if index < len(m.removalIgnore) && m.removalIgnore[index] {
		choices = " 删除  [忽略]"
	}
	cursor := "  "
	if m.removalCursor == index {
		cursor = "▸ "
	}
	return ansi.Wrap(cursor+choices+"  "+m.removalPaths[index], max(1, width-6), "")
}

func (m Model) removalAvailableRows() int {
	width := m.cardWidth()
	intro := m.removalIntro(width)
	// 汇总和继续按钮始终保留，文件名完整换行而非截断。
	fixed := append(intro, "删除 0 · 忽略 0 · 显示 0–0 / 0", "▸ 继续")
	return m.availableBodyHeight() - lipgloss.Height(m.styles.CardWarning.Width(width-2).Render(strings.Join(fixed, "\n")))
}

func (m Model) removalPageSize() int {
	width := m.cardWidth()
	rows := m.removalAvailableRows()
	start := max(0, min(m.removalScroll, max(0, len(m.removalPaths)-1)))
	count := 0
	for i := start; i < len(m.removalPaths); i++ {
		cost := lipgloss.Height(m.removalRow(i, width))
		if count > 0 && cost > rows {
			break
		}
		count++
		rows -= cost
		if rows <= 0 {
			break
		}
	}
	return max(1, count)
}

func (m Model) renderModRemoval(width int) string {
	lines := m.removalIntro(width)
	start := max(0, min(m.removalScroll, max(0, len(m.removalPaths)-1)))
	end := min(start+m.removalPageSize(), len(m.removalPaths))
	for i := start; i < end; i++ {
		lines = append(lines, m.removalRow(i, width))
	}
	ignored := 0
	for _, keep := range m.removalIgnore {
		if keep {
			ignored++
		}
	}
	lines = append(lines, fmt.Sprintf("删除 %d · 忽略 %d · 显示 %d–%d / %d", len(m.removalPaths)-ignored, ignored, start+1, end, len(m.removalPaths)))
	button := "  继续"
	if m.removalCursor == len(m.removalPaths) {
		button = "▸ 继续"
	}
	lines = append(lines, button)
	return m.styles.CardWarning.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderForceUpdate(width int) string {
	res := m.updateResult
	var lines []string
	lines = append(lines, m.styles.ErrorText.Bold(true).Render("▲ 需要强制升级客户端版本"))
	lines = append(lines, "")
	if res != nil {
		lines = append(lines, fmt.Sprintf(
			"当前版本 %s 低于最低兼容要求版本 %s（最新版本为 %s）。",
			m.styles.ErrorText.Render("v"+version.Version),
			m.styles.WarnText.Render("v"+res.Manifest.ForceVersion),
			m.styles.SuccessText.Render("v"+res.Manifest.LatestVersion),
		))
		lines = append(lines, m.styles.Label.Render("为防止旧版本补丁协议造成整合包文件冲突，请升级后再执行补丁操作。"))
		if len(res.Manifest.Changelog) > 0 {
			lines = append(lines, "")
			lines = append(lines, m.styles.SectionTitle.Render("版本更新内容："))
			for _, item := range res.Manifest.Changelog {
				lines = append(lines, "  • "+item)
			}
		}
		lines = append(lines, "")
		lines = append(lines, m.styles.Label.Render("下载地址: ")+m.styles.Value.Render(truncateMiddle(res.Manifest.ReleaseURL, width-16)))
	}
	lines = append(lines, "")
	lines = append(lines, m.styles.Muted.Render("Enter/o 下载 · r 重试检测 · q 退出"))
	card := m.styles.CardDanger.Width(width - 2).Render(strings.Join(lines, "\n"))
	if lipgloss.Height(card) > m.availableBodyHeight() {
		return m.renderCompactUpdate(width, true)
	}
	return card
}

func (m Model) versionNotice() string {
	if m.updateErr != "" {
		return "未能确认最新版本，检查失败。请返回主界面按 r 重试"
	}
	if m.updateResult != nil && m.updateResult.Unpublished {
		return "未能确认最新版本，远端尚未发布版本清单"
	}
	return ""
}

func (m Model) renderUpdateModal(width int) string {
	res := m.updateResult
	var lines []string
	if note := m.versionNotice(); note != "" {
		lines = append(lines, m.styles.WarnText.Render(note))
	} else if res == nil {
		lines = append(lines, "暂无版本信息")
	} else if res.Level == version.UpdateNone {
		lines = append(lines, m.styles.SuccessText.Bold(true).Render("✓ 当前客户端已是最新版本 (v"+version.Version+")"))
		lines = append(lines, m.styles.Label.Render(fmt.Sprintf(
			"远端最新: v%s  |  提示升级阈值: v%s  |  强制升级阈值: v%s",
			res.Manifest.LatestVersion, res.Manifest.PromptVersion, res.Manifest.ForceVersion,
		)))
	} else {
		lines = append(lines, m.styles.WarnText.Bold(true).Render("↑ 发现新版本 Yet-Another-GTNH-Patcher v"+res.Manifest.LatestVersion))
		lines = append(lines, fmt.Sprintf(
			"当前版本: v%s   →   最新版本: %s",
			version.Version,
			m.styles.SuccessText.Render("v"+res.Manifest.LatestVersion),
		))
		if len(res.Manifest.Changelog) > 0 {
			lines = append(lines, "")
			lines = append(lines, m.styles.SectionTitle.Render("更新说明："))
			for _, item := range res.Manifest.Changelog {
				lines = append(lines, "  • "+item)
			}
		}
		lines = append(lines, "")
		lines = append(lines, m.styles.Label.Render("发布页面: ")+m.styles.Value.Render(truncateMiddle(res.Manifest.ReleaseURL, width-16)))
	}
	lines = append(lines, "")
	hint := "Enter/Esc 继续使用"
	if m.hasDownloadPage() {
		hint = "o 打开下载页面 · " + hint
	}
	lines = append(lines, m.styles.Muted.Render(hint))
	card := m.styles.CardWarning.Width(width - 2).Render(strings.Join(lines, "\n"))
	if lipgloss.Height(card) > m.availableBodyHeight() {
		return m.renderCompactUpdate(width, false)
	}
	return card
}

func (m Model) renderCompactUpdate(width int, force bool) string {
	title := "客户端版本信息"
	if force {
		title = "▲ 需要强制升级客户端版本"
	}
	lines := []string{m.styles.SectionTitle.Render(title)}
	if note := m.versionNotice(); note != "" && !force {
		lines = append(lines, truncateEnd(note, width-8))
	} else if res := m.updateResult; res != nil {
		lines = append(lines, truncateEnd(fmt.Sprintf("当前 v%s · 最新 v%s", version.Version, res.Manifest.LatestVersion), width-8))
		if force {
			lines = append(lines, truncateEnd("最低兼容版本 v"+res.Manifest.ForceVersion+"，请升级后继续。", width-8))
		} else if res.Level == version.UpdateNone {
			lines = append(lines, "当前无需升级")
		}
		for i, item := range res.Manifest.Changelog {
			if i >= 2 {
				break
			}
			lines = append(lines, truncateEnd("• "+strings.ReplaceAll(item, "\n", " "), width-8))
		}
		if m.hasDownloadPage() {
			lines = append(lines, "完整说明和下载：按 o 打开发布页面", truncateMiddle(res.Manifest.ReleaseURL, width-8))
		}
	}
	style := m.styles.CardWarning
	if force {
		style = m.styles.CardDanger
	}
	return style.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderLogs(width, height int) string {
	if height < 4 {
		return ""
	}
	count := min(4, height-3)
	title := m.styles.SectionTitle.Render("最近状态日志")
	if m.screen == ScreenDashboard || m.screen == ScreenForceUpdate {
		title += m.styles.Muted.Render("（l 查看完整内容）")
	}
	lines := []string{title}
	if len(m.logs) == 0 {
		lines = append(lines, m.styles.Muted.Render("  暂无记录"))
	}
	for _, entry := range m.logs[max(0, len(m.logs)-count):] {
		prefix, style := "›", m.styles.Label
		switch entry.Level {
		case "err":
			prefix, style = "✗", m.styles.ErrorText
		case "warn":
			prefix, style = "!", m.styles.WarnText
		case "ok":
			prefix, style = "✓", m.styles.SuccessText
		}
		lines = append(lines, m.styles.Muted.Render(entry.Time)+" "+style.Render(prefix+" "+truncateEnd(strings.ReplaceAll(entry.Message, "\n", " "), width-20)))
	}
	return m.styles.Card.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderFooter() string {
	var pairs [][2]string
	switch m.screen {
	case ScreenGameDir:
		pairs = [][2]string{{"Enter", "确认"}, {"Tab/↑/↓", "候选"}}
		if m.confirmedDir.Valid {
			pairs = append(pairs, [2]string{"Esc", "返回"})
		}
		pairs = append(pairs, [2]string{"Ctrl+C", "退出"})
	case ScreenSettings:
		pairs = [][2]string{{"↑/↓", "选择项"}, {"←/→", "调整"}, {"Enter", "保存"}, {"Esc", "返回"}}
	case ScreenForceUpdate:
		pairs = [][2]string{{"Enter/o", "下载"}, {"r", "重试"}, {"l", "日志"}, {"q", "退出"}}
	case ScreenUpdateModal:
		if m.hasDownloadPage() {
			pairs = append(pairs, [2]string{"o", "下载"})
		}
		pairs = append(pairs, [2]string{"Enter/Esc", "继续使用"})
	case ScreenModRemoval:
		pairs = [][2]string{{"↑/↓", "选择项"}, {"←/→/空格", "删除/忽略"}, {"PgUp/PgDn", "翻页"}, {"End", "继续按钮"}, {"Enter", "确认"}, {"Esc", "取消"}}
	default:
		if m.busy {
			pairs = [][2]string{{"Esc", "取消任务"}, {"l", "日志"}, {"Ctrl+C", "清理后退出"}}
		} else {
			pairs = [][2]string{{"↑/↓", "选择"}, {"Enter", "执行"}, {"1/2/3", "更新"}, {"d", "目录"}, {"s", "设置"}, {"r", "刷新"}, {"u", "版本"}, {"l", "日志"}, {"q", "退出"}}
		}
	}
	parts := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		parts = append(parts, m.styles.FooterKey.Render(pair[0])+" "+m.styles.FooterDesc.Render(pair[1]))
	}
	return ansi.Wrap(strings.Join(parts, " · "), max(1, m.cardWidth()), "")
}

func (m Model) fullLogLines() []string {
	lines := []string{}
	width := max(1, m.width-4)
	for _, entry := range m.logs {
		text := entry.Time + " [" + entry.Level + "] " + entry.Message
		lines = append(lines, strings.Split(ansi.Wrap(text, width, ""), "\n")...)
	}
	return lines
}
func (m Model) renderFullLogs() string {
	if m.height < 4 {
		return truncateEnd("窗口过小 · Esc 返回", max(1, m.width))
	}
	lines := m.fullLogLines()
	page := max(1, m.height-3)
	start := max(0, min(m.logScroll, max(0, len(lines)-page)))
	end := min(start+page, len(lines))
	body := []string{truncateEnd("完整活动日志（仅本次会话）", max(1, m.width))}
	body = append(body, lines[start:end]...)
	body = append(body, truncateEnd(fmt.Sprintf("%d–%d / %d 行 · ↑/↓ PgUp/PgDn Home/End", min(start+1, len(lines)), end, len(lines)), max(1, m.width)), truncateEnd("Esc 返回 · Ctrl+C 清理后退出", max(1, m.width)))
	return strings.Join(body, "\n")
}

func (m Model) formatTranslationStatus() (string, string) {
	if m.checkingRemote {
		return m.styles.Muted.Render(m.spinner.View() + " 查询中"), "正在从 GitHub 查询 Translation-of-GTNH 最新发布..."
	}
	if m.transCheck != nil && m.transCheck.Incomplete {
		return m.styles.ErrorText.Render("上次汉化未完成"), "请先按 2 重新安装汉化，再启动游戏"
	}
	if m.transErr != "" {
		return m.styles.ErrorText.Render("查询失败"), m.transErr
	}
	if m.transCheck == nil {
		return m.styles.Muted.Render("待检查"), "来源: " + m.cfg.TranslationRepo
	}
	c := m.transCheck
	localStr := "未安装记录"
	if c.LocalTag != "" {
		localStr = c.LocalTag
	}
	remoteStr := fmt.Sprintf("%s (%s)", c.RemoteRelease.TagName, c.Asset.Name)
	if c.Asset.Size > 0 {
		remoteStr = fmt.Sprintf("%s (%s)", c.RemoteRelease.TagName, formatBytes(c.Asset.Size))
	}
	desc := fmt.Sprintf("本地: %s  →  远端: %s", localStr, remoteStr)
	if c.UpToDate {
		return m.styles.BadgeOK.Render("✓ 已是最新"), desc
	}
	return m.styles.BadgeUpdate.Render("↑ 可更新"), desc
}

func (m Model) formatModPatchStatus() (string, string) {
	if m.checkingRemote && strings.TrimSpace(m.cfg.ModPatchRepo) != "" {
		return m.styles.Muted.Render(m.spinner.View() + " 查询中"), "正在查询远端补丁清单..."
	}
	c := m.modPatchCheck
	if c.Mode == "manifest" && !c.Ready && c.StatusNote != "" {
		return m.styles.ErrorText.Render("清单不可用"), c.StatusNote
	}
	if m.modPatchErr != "" {
		return m.styles.ErrorText.Render("查询失败"), m.modPatchErr
	}
	if c.Mode == "" || !c.Ready {
		note := c.StatusNote
		if note == "" {
			note = "远端补丁源待检查（可在 [设置] 中指定 owner/repo）"
		}
		return m.styles.BadgePending.Render("○ 待配置/就绪"), note
	}
	localStr := "尚未同步"
	if c.LocalVersion != "" {
		localStr = shortRevision(c.LocalVersion)
	}
	desc := fmt.Sprintf("本地: %s → 远端: %s  |  %s", localStr, shortRevision(c.RemoteVersion), c.StatusNote)
	if c.UpToDate {
		return m.styles.BadgeOK.Render("✓ 已同步"), desc
	}
	return m.styles.BadgeUpdate.Render("↑ 待增量同步"), desc
}

func shortRevision(revision string) string {
	if len(revision) == 40 {
		return revision[:12]
	}
	return revision
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

func boolCN(v bool) string {
	if v {
		return "开启"
	}
	return "关闭"
}

func truncateEnd(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxCols {
		return s
	}
	if maxCols <= 4 {
		return ansi.Truncate(s, maxCols, "…")
	}
	var b strings.Builder
	cols := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if cols+rw+1 > maxCols {
			break
		}
		b.WriteRune(r)
		cols += rw
	}
	b.WriteRune('…')
	return b.String()
}

func truncateMiddle(s string, maxCols int) string {
	if maxCols <= 10 || lipgloss.Width(s) <= maxCols {
		return s
	}
	runes := []rune(s)
	headBudget := (maxCols - 3) / 2
	tailBudget := maxCols - 3 - headBudget

	var head []rune
	hw := 0
	for _, r := range runes {
		rw := lipgloss.Width(string(r))
		if hw+rw > headBudget {
			break
		}
		head = append(head, r)
		hw += rw
	}

	var tailRev []rune
	tw := 0
	for i := len(runes) - 1; i >= 0; i-- {
		rw := lipgloss.Width(string(runes[i]))
		if tw+rw > tailBudget {
			break
		}
		tailRev = append(tailRev, runes[i])
		tw += rw
	}
	for i, j := 0, len(tailRev)-1; i < j; i, j = i+1, j-1 {
		tailRev[i], tailRev[j] = tailRev[j], tailRev[i]
	}

	return string(head) + "..." + string(tailRev)
}
