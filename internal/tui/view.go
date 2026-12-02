package tui

import (
	"fmt"
	"strings"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
	"github.com/charmbracelet/lipgloss"
)

// View 渲染完整终端视图。
func (m Model) View() string {
	w := m.cardWidth()
	var sections []string

	sections = append(sections, m.renderHeader(w))

	// 若当前未使用代理（直连），在顶栏下方醒目给出红色直连提示条
	if !m.proxyState.UsingProxy {
		warnLine := m.styles.DirectBanner.Width(w - 2).Render(
			"! 当前处于直连模式（未使用代理）：访问 GitHub 可能缓慢或连接失败，建议开启系统代理或按 [s] 手动配置代理",
		)
		sections = append(sections, warnLine)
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

	if m.screen != ScreenLegacyMods {
		sections = append(sections, m.renderLogs(w))
	}
	sections = append(sections, m.renderFooter())

	content := lipgloss.JoinVertical(lipgloss.Left, sections...)
	return m.styles.AppFrame.Render(content)
}

func (m Model) cardWidth() int {
	w := m.width - 4
	if w < 68 {
		w = 68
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

	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left + "\n" + right
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m Model) renderDashboard(width int) string {
	inner := width - 6
	var blocks []string

	// 1. 实例状态卡片
	dirStatus := m.styles.BadgeOK.Render("✓ 已验证")
	if m.dirValidation.Kind == gamedir.KindMinecraftModded {
		dirStatus = m.styles.BadgePending.Render("● 通用整合包结构")
	}
	instBody := fmt.Sprintf(
		"%s  %s  %s\n%s  %s",
		m.styles.SectionTitle.Render("目标 GTNH 实例"),
		dirStatus,
		m.styles.Muted.Render("["+m.dirValidation.LayoutLabel+"]"),
		m.styles.Label.Render("游戏路径:"),
		m.styles.Value.Render(truncateMiddle(m.dirValidation.CleanedPath, inner-12)),
	)
	blocks = append(blocks, m.styles.Card.Width(width-2).Render(instBody))

	// 2. 补丁源概览与主菜单卡片
	transBadge, transSub := m.formatTranslationStatus()
	modBadge, modSub := m.formatModPatchStatus()

	type menuEntry struct {
		title string
		badge string
		desc  string
	}
	items := []menuEntry{
		{
			title: "[1] 更新 / 重装最新汉化包",
			badge: transBadge,
			desc:  transSub,
		},
		{
			title: "[2] 同步 Mod / Config 增量补丁 (__yagp__ 后缀)",
			badge: modBadge,
			desc:  modSub,
		},
		{
			title: "[3] 一键全部检查并更新",
			badge: m.styles.Muted.Render(fmt.Sprintf("%d 线程并发", m.cfg.DownloadThreads)),
			desc:  "按序更新最新汉化包并执行 Mod/Config 增量对齐",
		},
		{
			title: "[d] 切换 / 修改 .minecraft 游戏目录",
			badge: "",
			desc:  "支持标准 .minecraft、Prism/MultiMC 与 PCL2/HMCL 版本隔离目录",
		},
		{
			title: "[s] 网络代理、下载并发与仓库源设置",
			badge: m.styles.Muted.Render(m.proxyState.Source),
			desc:  fmt.Sprintf("并发线程: %d  |  过滤说明文档: %s", m.cfg.DownloadThreads, boolCN(m.cfg.ExcludeRootDocs)),
		},
		{
			title: "[r] 刷新远端版本与网络连通性状态",
			badge: "",
			desc:  "重新检测客户端更新、汉化 Release 版本及 GitHub 延迟",
		},
	}

	var menuLines []string
	menuLines = append(menuLines, m.styles.SectionTitle.Render("补丁管理与操作"))
	for i, it := range items {
		head := it.title
		if it.badge != "" {
			head += "  " + it.badge
		}
		if i == m.menuCursor {
			menuLines = append(menuLines, m.styles.MenuSelected.Render(head))
		} else {
			menuLines = append(menuLines, m.styles.MenuItem.Render(head))
		}
		menuLines = append(menuLines, m.styles.MenuDesc.Render(truncateEnd(it.desc, inner-4)))
	}
	blocks = append(blocks, m.styles.CardFocused.Width(width-2).Render(strings.Join(menuLines, "\n")))

	// 3. 运行时实时多线程进度面板
	if m.busy {
		blocks = append(blocks, m.renderProgressCard(width))
	}

	return lipgloss.JoinVertical(lipgloss.Left, blocks...)
}

func (m Model) renderProgressCard(width int) string {
	p := m.curProgress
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
	lines = append(lines, m.styles.Label.Render("请输入或粘贴整合包所在的 .minecraft 路径（支持直接粘贴带引号路径）："))
	lines = append(lines, "")
	lines = append(lines, m.dirInput.View())
	lines = append(lines, "")

	// 实时合法性校验状态展示
	v := m.dirValidation
	switch {
	case v.Valid && v.Kind == gamedir.KindGTNHVerified:
		lines = append(lines, m.styles.SuccessText.Render("✓ "+v.Summary))
	case v.Valid:
		lines = append(lines, m.styles.WarnText.Render("● "+v.Summary))
	case v.Kind == gamedir.KindLauncherOuter && len(v.Suggestions) > 0:
		lines = append(lines, m.styles.WarnText.Render("↪ "+v.Summary))
		lines = append(lines, m.styles.Value.Render("  推荐按 [Tab] 切换至: "+truncateMiddle(v.Suggestions[0], inner-22)))
	default:
		lines = append(lines, m.styles.ErrorText.Render("✗ "+v.Summary))
	}

	if len(m.dirCandidates) > 0 {
		lines = append(lines, "")
		lines = append(lines, m.styles.Label.Render("历史记录与本机自动发现的候选目录（按 ↑/↓ 快速填入）："))
		limit := len(m.dirCandidates)
		if limit > 4 {
			limit = 4
		}
		for i := 0; i < limit; i++ {
			prefix := "  "
			style := m.styles.Muted
			if m.dirInput.Value() == m.dirCandidates[i] {
				prefix = "▸ "
				style = m.styles.Value
			}
			lines = append(lines, style.Render(prefix+truncateMiddle(m.dirCandidates[i], inner-4)))
		}
	}

	lines = append(lines, "")
	hint := "按 [Enter] 验证并进入主界面  |  [Tab] 采纳隔离实例建议"
	if gamedir.Validate(m.cfg.GameDir).Valid {
		hint += "  |  [Esc] 返回主界面"
	}
	lines = append(lines, m.styles.Muted.Render(hint))

	return m.styles.CardFocused.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderSettings(width int) string {
	var lines []string
	lines = append(lines, m.styles.SectionTitle.Render("网络代理、并发下载与补丁源设置"))
	lines = append(lines, "")

	modeLabel := map[config.ProxyMode]string{
		config.ProxyModeSystem: "◄ 跟随系统代理（推荐 · 自动读取 Windows 注册表 / 环境变量） ►",
		config.ProxyModeCustom: "◄ 手动指定代理地址 ►",
		config.ProxyModeDirect: "◄ 强制直连（不使用代理 · 顶栏红色警示） ►",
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
	lines = append(lines, m.styles.Muted.Render("按 [↑/↓] 选择设置项  |  [Enter] 保存并立即生效  |  [Esc] 取消返回"))
	return m.styles.CardFocused.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) legacyPageSize() int {
	// 为顶栏、警示、确认按钮与页脚预留空间，长列表可滚动查看。
	return max(1, min(len(m.legacyMods), m.height-22))
}

func (m Model) renderLegacyMods(width int) string {
	lines := []string{
		m.styles.SectionTitle.Render("接管手动安装的附属 Mod"),
		m.styles.WarnText.Render("检测到存在手动安装的附属Mod，将会删除Mod并由YAGP进行管理，是否继续？"),
		m.styles.Label.Render("受管版本安装成功后才删除下列文件；取消将保留文件并停止本次更新。"),
		m.styles.Muted.Render("目标: " + truncateMiddle(m.dirValidation.CleanedPath, width-14)),
		"",
	}
	pageSize := m.legacyPageSize()
	start := max(0, min(m.legacyScroll, len(m.legacyMods)-pageSize))
	end := min(start+pageSize, len(m.legacyMods))
	for _, name := range m.legacyMods[start:end] {
		lines = append(lines, m.styles.Value.Render("  • "+name))
	}
	lines = append(lines, m.styles.Muted.Render(fmt.Sprintf("共 %d 个文件 · 显示 %d–%d · ↑/↓ 或 PgUp/PgDn 滚动", len(m.legacyMods), start+1, end)), "")
	if m.legacyContinue {
		lines = append(lines, m.styles.MenuItem.Render("  取消  ")+"    "+m.styles.MenuSelected.Render("▸ 继续接管"))
	} else {
		lines = append(lines, m.styles.MenuSelected.Render("▸ 取消  ")+"    "+m.styles.MenuItem.Render("  继续接管"))
	}
	lines = append(lines, m.styles.Muted.Render("←/→ 切换 · Enter 确认 · Y 继续 · N/Esc 取消"))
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
		lines = append(lines, m.styles.Label.Render("下载地址: ")+m.styles.Value.Render(res.Manifest.ReleaseURL))
	}
	lines = append(lines, "")
	lines = append(lines, m.styles.Muted.Render("按 [Enter / o] 在浏览器打开下载页面  |  [r] 重新检测  |  [q] 退出程序"))
	return m.styles.CardDanger.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderUpdateModal(width int) string {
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
			for _, item := range res.Manifest.Changelog {
				lines = append(lines, "  • "+item)
			}
		}
		lines = append(lines, "")
		lines = append(lines, m.styles.Label.Render("发布页面: ")+m.styles.Value.Render(res.Manifest.ReleaseURL))
	}
	lines = append(lines, "")
	lines = append(lines, m.styles.Muted.Render("按 [o] 打开 GitHub Release 下载页  |  按 [Enter / Esc] 关闭提示继续使用"))
	return m.styles.CardWarning.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderLogs(width int) string {
	var lines []string
	lines = append(lines, m.styles.Label.Render("最近状态日志"))
	if len(m.logs) == 0 {
		lines = append(lines, m.styles.Muted.Render("  暂无记录"))
	} else {
		start := 0
		if len(m.logs) > 4 {
			start = len(m.logs) - 4
		}
		for _, entry := range m.logs[start:] {
			prefix := "·"
			style := m.styles.Muted
			switch entry.Level {
			case "ok":
				prefix = "✓"
				style = m.styles.SuccessText
			case "warn":
				prefix = "!"
				style = m.styles.WarnText
			case "err":
				prefix = "✗"
				style = m.styles.ErrorText
			case "info":
				prefix = "›"
				style = m.styles.Label
			}
			msg := truncateEnd(entry.Message, width-20)
			lines = append(lines, fmt.Sprintf("%s %s %s", m.styles.Muted.Render(entry.Time), style.Render(prefix), style.Render(msg)))
		}
	}
	return m.styles.Card.Width(width - 2).Render(strings.Join(lines, "\n"))
}

func (m Model) renderFooter() string {
	var pairs [][2]string
	switch m.screen {
	case ScreenGameDir:
		pairs = [][2]string{{"Enter", "验证确认"}, {"Tab", "隔离实例定位"}, {"↑/↓", "历史候选"}, {"Ctrl+C", "退出"}}
	case ScreenSettings:
		pairs = [][2]string{{"↑/↓", "选择项"}, {"←/→", "切换值"}, {"Enter", "保存生效"}, {"Esc", "取消"}}
	case ScreenForceUpdate:
		pairs = [][2]string{{"Enter/o", "打开下载页"}, {"r", "重试检测"}, {"q", "退出"}}
	case ScreenUpdateModal:
		pairs = [][2]string{{"o", "打开下载页"}, {"Enter/Esc", "继续使用"}}
	case ScreenLegacyMods:
		pairs = [][2]string{{"↑/↓", "滚动列表"}, {"←/→", "选择"}, {"Enter", "确认"}, {"Y", "继续"}, {"N/Esc", "取消"}}
	default:
		pairs = [][2]string{
			{"↑/↓", "选择"},
			{"Enter", "执行"},
			{"1/2/3", "快捷更新"},
			{"d", "目录"},
			{"s", "设置/代理"},
			{"r", "刷新"},
			{"u", "版本信息"},
			{"q", "退出"},
		}
	}

	var parts []string
	for _, p := range pairs {
		parts = append(parts, m.styles.FooterKey.Render(p[0])+" "+m.styles.FooterDesc.Render(p[1]))
	}
	return " " + strings.Join(parts, "   ")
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
	if maxCols <= 4 || lipgloss.Width(s) <= maxCols {
		return s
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
