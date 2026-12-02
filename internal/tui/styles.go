package tui

import "github.com/charmbracelet/lipgloss"

// 调色板：采用柔和现代暗色/亮色自适应色阶，保证 Windows Terminal、PowerShell 与 Linux 终端均清晰通透。
var (
	ColorBrand      = lipgloss.Color("#38BDF8") // 天青蓝主色
	ColorBrandBg    = lipgloss.Color("#0284C7")
	ColorAccent     = lipgloss.Color("#818CF8") // 靛紫点缀
	ColorSuccess    = lipgloss.Color("#34D399") // 翠绿（代理正常 / 校验通过）
	ColorSuccessBg  = lipgloss.Color("#065F46")
	ColorWarning    = lipgloss.Color("#FBBF24") // 琥珀黄（待更新 / 隔离目录提示）
	ColorDanger     = lipgloss.Color("#F87171") // 亮珊瑚红（错误文本）
	ColorDangerPure = lipgloss.Color("#DC2626") // 醒目正红底色（未使用代理直连高亮警示）
	ColorDangerText = lipgloss.Color("#FEF2F2")
	ColorText       = lipgloss.Color("#F1F5F9")
	ColorSubtle     = lipgloss.Color("#94A3B8")
	ColorMuted      = lipgloss.Color("#64748B")
	ColorBorder     = lipgloss.Color("#334155")
	ColorBorderAct  = lipgloss.Color("#38BDF8")
	ColorCardBg     = lipgloss.Color("#0F172A")
)

// Styles 聚合界面各组件样式定义。
type Styles struct {
	AppFrame       lipgloss.Style
	BrandBadge     lipgloss.Style
	TitleText      lipgloss.Style
	VersionText    lipgloss.Style
	UpdatePill     lipgloss.Style
	ProxyConnected lipgloss.Style
	ProxyDirectRed lipgloss.Style
	DirectBanner   lipgloss.Style

	Card         lipgloss.Style
	CardFocused  lipgloss.Style
	CardDanger   lipgloss.Style
	CardWarning  lipgloss.Style
	SectionTitle lipgloss.Style
	Label        lipgloss.Style
	Value        lipgloss.Style
	Muted        lipgloss.Style
	SuccessText  lipgloss.Style
	WarnText     lipgloss.Style
	ErrorText    lipgloss.Style

	MenuItem     lipgloss.Style
	MenuSelected lipgloss.Style
	MenuDesc     lipgloss.Style

	BadgeOK      lipgloss.Style
	BadgeUpdate  lipgloss.Style
	BadgePending lipgloss.Style

	FooterKey  lipgloss.Style
	FooterDesc lipgloss.Style
}

// DefaultStyles 生成一套协调精致的默认视觉样式。
func DefaultStyles() Styles {
	return Styles{
		AppFrame: lipgloss.NewStyle().
			Padding(1, 2),

		BrandBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(ColorBrandBg).
			Padding(0, 1),

		TitleText: lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorText),

		VersionText: lipgloss.NewStyle().
			Foreground(ColorSubtle),

		UpdatePill: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0F172A")).
			Background(ColorWarning).
			Padding(0, 1),

		ProxyConnected: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#ECFDF5")).
			Background(ColorSuccessBg).
			Padding(0, 1),

		// 未使用代理（直连）必须以醒目红色标出
		ProxyDirectRed: lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorDangerText).
			Background(ColorDangerPure).
			Padding(0, 1),

		DirectBanner: lipgloss.NewStyle().
			Foreground(ColorDanger).
			Border(lipgloss.NormalBorder(), false, false, false, true).
			BorderForeground(ColorDangerPure).
			PaddingLeft(1),

		Card: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorder).
			Padding(0, 2),

		CardFocused: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorBorderAct).
			Padding(0, 2),

		CardDanger: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorDangerPure).
			Padding(1, 2),

		CardWarning: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(ColorWarning).
			Padding(1, 2),

		SectionTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorBrand),

		Label: lipgloss.NewStyle().
			Foreground(ColorSubtle),

		Value: lipgloss.NewStyle().
			Foreground(ColorText),

		Muted: lipgloss.NewStyle().
			Foreground(ColorMuted),

		SuccessText: lipgloss.NewStyle().
			Foreground(ColorSuccess),

		WarnText: lipgloss.NewStyle().
			Foreground(ColorWarning),

		ErrorText: lipgloss.NewStyle().
			Foreground(ColorDanger),

		MenuItem: lipgloss.NewStyle().
			Foreground(ColorText).
			PaddingLeft(2),

		MenuSelected: lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorBrand).
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(ColorBrand).
			PaddingLeft(1),

		MenuDesc: lipgloss.NewStyle().
			Foreground(ColorSubtle).
			PaddingLeft(2),

		BadgeOK: lipgloss.NewStyle().
			Foreground(ColorSuccess).
			Bold(true),

		BadgeUpdate: lipgloss.NewStyle().
			Foreground(ColorBrand).
			Bold(true),

		BadgePending: lipgloss.NewStyle().
			Foreground(ColorWarning),

		FooterKey: lipgloss.NewStyle().
			Bold(true).
			Foreground(ColorBrand),

		FooterDesc: lipgloss.NewStyle().
			Foreground(ColorMuted),
	}
}
