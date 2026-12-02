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
	if m.windowTooSmall() {
		return m.renderSmallWindow()
	}
	return m.renderMainContent()
}

// 按实际渲染结果判断是否能审阅当前界面，输入处理采用同一判定。
func (m Model) windowTooSmall() bool {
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
		sections = append(sections, m.styles.ErrorText.Render("▲ 直连模式（未使用代理） · 如连接失败请检查网络/代理"))
	}
	switch m.screen {
	case ScreenForceUpdate:
		sections = append(sections, m.renderForceUpdate(w))
	case ScreenUpdateModal:
		sections = append(sections, m.renderUpdateModal(w))
	case ScreenLegacyMods:
		sections = append(sections, m.renderLegacyMods(w))
	case ScreenGameDir:
		sections = append(sections, m.renderGameDirWizard(w))
	case ScreenSettings:
		sections = append(sections, m.renderSettings(w))
	default:
		sections = append(sections, m.renderDashboard(w))
	}
	if m.screen != ScreenLegacyMods && m.screen != ScreenForceUpdate && m.screen != ScreenUpdateModal {
		sections = append(sections, m.renderLogs(w))
	}
	sections = append(sections, m.renderFooter())
	return m.styles.AppFrame.Render(lipgloss.JoinVertical(lipgloss.Left, sections...))
}

// 卡片高度扣除固定区域后再分配，避免候选项或长更新说明把操作键挤出视图。
func (m Model) availableBodyHeight() int {
	width := m.cardWidth()
	used := m.styles.AppFrame.GetVerticalFrameSize() + lipgloss.Height(m.renderHeader(width)) + lipgloss.Height(m.renderFooter())
	if !m.proxyState.UsingProxy {
		used++
	}
	if m.screen != ScreenLegacyMods && m.screen != ScreenForceUpdate && m.screen != ScreenUpdateModal {
		used += lipgloss.Height(m.renderLogs(width))
	}
	return max(0, m.height-used)
}

func (m Model) compact() bool { return m.height < 40 || m.width < 90 }

func (m Model) renderSmallWindow() string {
	lines := []string{"YAGP · 请放大终端窗口（建议至少 80×24）"}
	if m.busy {
		lines = append(lines, "目标: "+m.confirmedDir.CleanedPath, m.busyTitle, m.curProgress.Description, "Esc 取消任务 · Ctrl+C 等待清理后退出")
	} else {
		lines = append(lines, "Ctrl+C 退出；确认名单需放大窗口后查看")
	}
	for i := range lines {
		lines[i] = truncateEnd(lines[i], max(1, m.width))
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
	transBadge, transSub := m.formatTranslationStatus()
	modBadge, modSub := m.formatModPatchStatus()
	dirLabel := "✓ 已验证"
	if m.confirmedDir.Kind == gamedir.KindMinecraftModded {
		dirLabel = "通用整合包，请确认用途"
	}
	target := m.styles.SectionTitle.Render("目标实例 · "+dirLabel) + "\n" + m.styles.Value.Render(truncateMiddle(m.confirmedDir.CleanedPath, width-6))
	if m.busy && m.compact() {
		return target + "\n" + m.renderProgressCard(width)
	}
	entries := []struct{ title, desc string }{
		{"[1] 全部更新（汉化 + Mod/Config）", "先准备补丁，再更新汉化并应用补丁"},
		{"[2] 更新 / 重装汉化  " + transBadge, transSub},
		{"[3] 同步 Mod / Config  " + modBadge, modSub},
		{"[d] 切换游戏目录", "支持标准目录与隔离实例"},
		{"[s] 代理、下载线程与补丁源设置", fmt.Sprintf("并发 %d 线程", m.cfg.DownloadThreads)},
		{"[r] 刷新远端版本和连接状态", "重新查询客户端、汉化与补丁状态"},
	}
	lines := []string{target}
	for i, item := range entries {
		style := m.styles.MenuItem
		if i == m.menuCursor {
			style = m.styles.MenuSelected
		}
		lines = append(lines, style.Render(ansi.Truncate(item.title, max(1, width-4), "…")))
		if !m.compact() {
			lines = append(lines, m.styles.MenuDesc.Render(truncateEnd(item.desc, width-6)))
		}
	}
	if m.busy {
		lines = append(lines, m.renderProgressCard(width))
	}
	return strings.Join(lines, "\n")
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
	// 小窗口移除装饰空行，再按卡片的实际折行高度收缩候选窗口。
	if m.compact() {
		compactLines := make([]string, 0, len(lines))
		for _, line := range lines {
			if line != "" {
				compactLines = append(compactLines, line)
			}
		}
		lines = compactLines
	}
	limit := min(4, len(m.dirCandidates))
	for {
		content := append([]string(nil), lines...)
		if limit > 0 {
			if !m.compact() {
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
		if !m.compact() {
			content = append(content, "")
		}
		content = append(content, m.styles.Muted.Render(hint))
		card := m.styles.CardFocused.Width(width - 2).Render(strings.Join(content, "\n"))
		if limit <= 1 || lipgloss.Height(card) <= m.availableBodyHeight() {
			return card
		}
		limit--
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

func (m Model) legacyPageSize() int {
	// 为顶栏、警示、确认按钮与页脚预留空间，长列表可滚动查看。
	rows, width := max(1, m.height-17), max(1, m.cardWidth()-6)
	start := max(0, min(m.legacyScroll, max(0, len(m.legacyMods)-1)))
	count := 0
	for _, name := range m.legacyMods[start:] {
		cost := lipgloss.Height(ansi.Wrap("• "+name, width, ""))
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

func (m Model) renderLegacyMods(width int) string {
	title := "接管手动安装的附属 Mod"
	warning := "以下手动 Mod 将在受管替代包安装成功后删除，是否继续？"
	if m.clearManaged {
		title = "确认清空受管 Mod"
		warning = "远端补丁未包含受管 Mod；继续将删除下列全部受管 Mod。"
	}
	lines := []string{m.styles.SectionTitle.Render(title), m.styles.WarnText.Render(warning), "目标: " + truncateMiddle(m.confirmedDir.CleanedPath, width-12)}
	page := m.legacyPageSize()
	start := max(0, min(m.legacyScroll, max(0, len(m.legacyMods)-1)))
	end := min(start+page, len(m.legacyMods))
	for _, name := range m.legacyMods[start:end] {
		lines = append(lines, "• "+name)
	}
	lines = append(lines, fmt.Sprintf("共 %d 个文件 · 显示 %d–%d · PgUp/PgDn 翻页", len(m.legacyMods), start+1, end))
	if m.legacyContinue {
		lines = append(lines, "  取消     ▸ 继续")
	} else {
		lines = append(lines, "▸ 取消       继续")
	}
	lines = append(lines, "←/→ 选择 · Enter 确认 · Y 继续 · N/Esc 取消")
	return m.styles.CardWarning.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderForceUpdate(width int) string {
	if m.compact() {
		return m.renderCompactUpdate(width, true)
	}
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
			for i, item := range res.Manifest.Changelog {
				if m.compact() && i >= 2 {
					lines = append(lines, "  更多更新说明请查看下载页面")
					break
				}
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

func (m Model) renderUpdateModal(width int) string {
	if m.compact() {
		return m.renderCompactUpdate(width, false)
	}
	res := m.updateResult
	var lines []string
	if res == nil {
		lines = append(lines, "暂无版本信息")
	} else if res.Level == version.UpdateNone {
		lines = append(lines, m.styles.SuccessText.Bold(true).Render("✓ 当前客户端已是最新版本 (v"+version.Version+")"))
		if res.Unpublished {
			lines = append(lines, m.styles.Muted.Render("说明：远端仓库尚未推送首个 version.json，待发布后自动接入在线版本控制。"))
		} else {
			lines = append(lines, m.styles.Label.Render(fmt.Sprintf(
				"远端最新: v%s  |  提示升级阈值: v%s  |  强制升级阈值: v%s",
				res.Manifest.LatestVersion, res.Manifest.PromptVersion, res.Manifest.ForceVersion,
			)))
		}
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
			for i, item := range res.Manifest.Changelog {
				if m.compact() && i >= 2 {
					lines = append(lines, "  更多更新说明请查看下载页面")
					break
				}
				lines = append(lines, "  • "+item)
			}
		}
		lines = append(lines, "")
		lines = append(lines, m.styles.Label.Render("发布页面: ")+m.styles.Value.Render(truncateMiddle(res.Manifest.ReleaseURL, width-16)))
	}
	lines = append(lines, "")
	lines = append(lines, m.styles.Muted.Render("o 打开下载页面 · Enter/Esc 继续使用"))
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
	if res := m.updateResult; res != nil {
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
		lines = append(lines, "完整说明和下载：按 o 打开发布页面", truncateMiddle(res.Manifest.ReleaseURL, width-8))
	}
	return m.styles.CardWarning.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderLogs(width int) string {
	count := 4
	if m.compact() {
		count = 2
	}
	lines := []string{m.styles.Label.Render("最近日志（l 查看完整内容）")}
	for _, entry := range m.logs[max(0, len(m.logs)-count):] {
		style := m.styles.Label
		if entry.Level == "err" {
			style = m.styles.ErrorText
		} else if entry.Level == "warn" {
			style = m.styles.WarnText
		} else if entry.Level == "ok" {
			style = m.styles.SuccessText
		}
		lines = append(lines, style.Render(entry.Time+" "+truncateEnd(entry.Message, width-10)))
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderFooter() string {
	var hint string
	switch m.screen {
	case ScreenGameDir:
		hint = "Enter 确认 · Tab/↑/↓ 候选 · Ctrl+C 退出"
	case ScreenSettings:
		hint = "↑/↓ 选择 · ←/→ 调整 · Enter 保存 · Esc 返回"
	case ScreenForceUpdate:
		hint = "Enter/o 下载 · r 重试 · l 日志 · q 退出"
	case ScreenUpdateModal:
		hint = "o 下载 · Enter/Esc 继续使用"
	case ScreenLegacyMods:
		hint = "↑/↓ 滚动 · ←/→ 选择 · Enter 确认 · Esc 取消"
	default:
		if m.busy {
			hint = "Esc 取消任务 · l 日志 · Ctrl+C 清理后退出"
		} else {
			hint = "↑/↓ 选择 · 1/2/3 更新 · d 目录 · s 设置 · l 日志 · q 退出"
		}
	}
	return ansi.Wrap(hint, max(1, m.cardWidth()), "")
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
	if c.Mode == "manifest" && !c.Ready {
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
		localStr = c.LocalVersion
	}
	desc := fmt.Sprintf("%s  |  本地: %s → 远端: %s", c.StatusNote, localStr, c.RemoteVersion)
	if c.UpToDate {
		return m.styles.BadgeOK.Render("✓ 已同步"), desc
	}
	return m.styles.BadgeUpdate.Render("↑ 待增量同步"), desc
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
