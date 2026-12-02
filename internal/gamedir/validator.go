package gamedir

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Kind 表示目录识别类型。
type Kind int

const (
	KindInvalid         Kind = iota // 不合法目录
	KindLauncherOuter               // 选到了启动器外层目录或开启版本隔离的外层 .minecraft（需切换到内层实例目录）
	KindMinecraftModded             // 合法的整合包目录（含 mods 与 config），但未检出典型 GTNH 专属标记
	KindGTNHVerified                // 校验通过的标准或隔离版 GTNH 实例目录
)

// Result 包含对用户输入路径的完整校验结果与智能修正建议。
type Result struct {
	CleanedPath string   // 去除引号、展开 ~ 并规整后的绝对路径
	Valid       bool     // 是否允许直接作为补丁目标目录
	Kind        Kind     // 识别分类
	LayoutLabel string   // 目录形态标签（如 "标准 .minecraft"、"PCL2/HMCL 版本隔离"、"Prism/MMC 实例"）
	Summary     string   // 面向用户的单行结论说明
	Markers     []string // 命中的 GTNH 特征项（用于界面展示增强可信度）
	Suggestions []string // 若选到外层目录，自动探测出的候选内层实例目录
}

var gtnhConfigMarkers = []struct {
	rel  string
	name string
}{
	{"config/GregTech", "GregTech 配置"},
	{"config/txloader", "TX Loader 资源目录"},
	{"config/betterquesting", "BetterQuesting 任务书"},
	{"config/dreamcraft.cfg", "DreamCraft 核心配置"},
	{"GregTech.lang", "GregTech 语言文件"},
	{"GregTech_US.lang", "GregTech 英文基准语言文件"},
}

var gtnhModPrefixes = []string{
	"gregtech",
	"dreamcraft",
	"newhorizonscoremod",
	"gtnh",
	"bartworks",
	"gtplusplus",
	"txloader",
	"hodgepodge",
	"angelica",
	"betterquesting",
}

// SanitizeInput 清理用户在输入框中粘贴的路径（剥离首尾空白与成对引号，展开 ~）。
func SanitizeInput(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	if s == "" {
		return ""
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			s = filepath.Join(home, s[1:])
		}
	}
	if abs, err := filepath.Abs(s); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(s)
}

// Validate 对指定路径执行 GTNH / Minecraft 游戏实例合法性校验。
func Validate(rawPath string) Result {
	clean := SanitizeInput(rawPath)
	if clean == "" {
		return Result{
			Kind:    KindInvalid,
			Summary: "请输入 GTNH 游戏所在的 .minecraft 目录路径",
		}
	}

	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{
				CleanedPath: clean,
				Kind:        KindInvalid,
				Summary:     "目录不存在，请检查路径拼写是否正确",
			}
		}
		return Result{
			CleanedPath: clean,
			Kind:        KindInvalid,
			Summary:     fmt.Sprintf("无法访问该路径: %v", err),
		}
	}
	if !info.IsDir() {
		return Result{
			CleanedPath: clean,
			Kind:        KindInvalid,
			Summary:     "指定路径是一个文件而非文件夹，请指定到 .minecraft 目录",
		}
	}

	// 1. 先探测是否存在内层隔离实例（例如选到了 Prism 实例外层目录，或选到了开启版本隔离的外层 .minecraft）
	innerSuggestions := findInnerInstances(clean)
	markers := detectGTNHMarkers(clean)
	hasMods := dirExists(filepath.Join(clean, "mods"))
	hasConfig := dirExists(filepath.Join(clean, "config"))
	layout := classifyLayout(clean)

	// 若当前目录自身不具备 GTNH 特征（或根本没有 mods+config），而子目录存在明确实例，优先提示切换到内层目录
	if len(markers) == 0 && len(innerSuggestions) > 0 && !(hasMods && hasConfig && isMinecraftNamed(clean)) {
		return Result{
			CleanedPath: clean,
			Valid:       false,
			Kind:        KindLauncherOuter,
			LayoutLabel: "外层启动器目录",
			Summary:     fmt.Sprintf("检测到内层隔离实例目录（共 %d 个），请按 Tab 键一键定位到具体实例目录", len(innerSuggestions)),
			Suggestions: innerSuggestions,
		}
	}

	// 即使当前是 .minecraft 且有空的 mods/config，只要没有 GTNH 标记且 versions/<ver> 下有明确的 GTNH 隔离实例，也拦截提醒
	if len(markers) == 0 && len(innerSuggestions) > 0 {
		for _, sug := range innerSuggestions {
			if len(detectGTNHMarkers(sug)) > 0 {
				return Result{
					CleanedPath: clean,
					Valid:       false,
					Kind:        KindLauncherOuter,
					LayoutLabel: "PCL2/HMCL 外层 .minecraft",
					Summary:     "检测到开启了版本隔离，GTNH 本体位于 versions 子目录中，请按 Tab 定位到隔离目录",
					Suggestions: innerSuggestions,
				}
			}
		}
	}

	// 外层目录只提供定位建议；只有准备把当前目录作为目标时才检查其链接边界。
	root, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return Result{CleanedPath: clean, Kind: KindInvalid, Summary: fmt.Sprintf("无法解析实例目录: %v", err)}
	}
	for _, rel := range []string{"mods", "config", "scripts", "resources", "resourcepacks", "shaderpacks"} {
		if _, err := ResolveTarget(root, rel, true); err != nil {
			return Result{CleanedPath: clean, Kind: KindInvalid, Summary: err.Error()}
		}
	}

	// 2. 当前目录自身已检出 GTNH 专属特征，且包含 config 或 mods
	if len(markers) > 0 && (hasMods || hasConfig) {
		if layout == "" {
			layout = "独立游戏实例"
		}
		if err := checkDirWritable(clean); err != nil {
			return Result{
				CleanedPath: clean,
				Valid:       false,
				Kind:        KindInvalid,
				LayoutLabel: layout,
				Summary:     fmt.Sprintf("目录缺少写入权限，无法覆盖补丁文件: %v", err),
			}
		}
		return Result{
			CleanedPath: clean,
			Valid:       true,
			Kind:        KindGTNHVerified,
			LayoutLabel: layout,
			Markers:     markers,
			Summary:     fmt.Sprintf("校验通过（%s · 命中 %s）", layout, strings.Join(limitSlice(markers, 2), "、")),
		}
	}

	// 3. 未命中 GTNH 特征，但属于合法的整合包结构（满足 .minecraft / Prism 实例 / 版本隔离目录，且同时存在 mods 与 config）
	if hasMods && hasConfig && layout != "" {
		if err := checkDirWritable(clean); err != nil {
			return Result{
				CleanedPath: clean,
				Valid:       false,
				Kind:        KindInvalid,
				LayoutLabel: layout,
				Summary:     fmt.Sprintf("目录缺少写入权限: %v", err),
			}
		}
		return Result{
			CleanedPath: clean,
			Valid:       true,
			Kind:        KindMinecraftModded,
			LayoutLabel: layout,
			Summary:     fmt.Sprintf("目录结构有效（%s，含 mods/config；未检出明显 GTNH 特征，请确认为 GTNH 实例）", layout),
		}
	}

	// 4. 其它不满足条件的情况，给出针对性原因
	if isMinecraftNamed(clean) {
		return Result{
			CleanedPath: clean,
			Valid:       false,
			Kind:        KindInvalid,
			Summary:     "该 .minecraft 目录下缺少 mods 或 config 文件夹（若使用版本隔离，请检查 versions 子目录）",
			Suggestions: innerSuggestions,
		}
	}

	return Result{
		CleanedPath: clean,
		Valid:       false,
		Kind:        KindInvalid,
		Summary:     "不合法的游戏目录：请指定包含 mods 与 config 的 .minecraft 目录（或版本隔离实例目录）",
		Suggestions: innerSuggestions,
	}
}

// DiscoverNearby 在程序所在目录、当前工作目录及其相邻层级快速扫描本地可用的 GTNH 实例候选路径。
func DiscoverNearby(extraSeeds ...string) []string {
	var seeds []string
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		seeds = append(seeds, exeDir, filepath.Dir(exeDir))
	}
	if cwd, err := os.Getwd(); err == nil {
		seeds = append(seeds, cwd, filepath.Dir(cwd))
	}
	seeds = append(seeds, extraSeeds...)

	seen := make(map[string]struct{})
	var verified []string
	var modded []string

	addCandidate := func(p string) {
		p = filepath.Clean(p)
		key := normKey(p)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		res := Validate(p)
		if res.Valid {
			if res.Kind == KindGTNHVerified {
				verified = append(verified, res.CleanedPath)
			} else {
				modded = append(modded, res.CleanedPath)
			}
			return
		}
		for _, sug := range res.Suggestions {
			sKey := normKey(sug)
			if _, ok := seen[sKey]; ok {
				continue
			}
			seen[sKey] = struct{}{}
			sRes := Validate(sug)
			if sRes.Valid {
				if sRes.Kind == KindGTNHVerified {
					verified = append(verified, sRes.CleanedPath)
				} else {
					modded = append(modded, sRes.CleanedPath)
				}
			}
		}
	}

	for _, seed := range seeds {
		if seed == "" {
			continue
		}
		addCandidate(seed)
		addCandidate(filepath.Join(seed, ".minecraft"))
		addCandidate(filepath.Join(seed, "minecraft"))
		if entries, err := os.ReadDir(filepath.Join(seed, "instances")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					addCandidate(filepath.Join(seed, "instances", e.Name()))
				}
			}
		}
	}

	return append(verified, modded...)
}

func detectGTNHMarkers(dir string) []string {
	var hits []string
	for _, m := range gtnhConfigMarkers {
		p := filepath.Join(dir, filepath.FromSlash(m.rel))
		if pathExists(p) {
			hits = append(hits, m.name)
		}
	}

	entries, err := os.ReadDir(filepath.Join(dir, "mods"))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			lower := strings.ToLower(e.Name())
			if !strings.HasSuffix(lower, ".jar") && !strings.HasSuffix(lower, ".disabled") {
				continue
			}
			for _, prefix := range gtnhModPrefixes {
				if strings.Contains(lower, prefix) {
					hits = append(hits, "GTNH 核心模组")
					return hits
				}
			}
		}
	}
	return hits
}

func findInnerInstances(dir string) []string {
	var gtnhHits []string
	var otherHits []string

	checkAndAdd := func(cand string) {
		if !dirExists(cand) {
			return
		}
		hasMods := dirExists(filepath.Join(cand, "mods"))
		hasConfig := dirExists(filepath.Join(cand, "config"))
		markers := detectGTNHMarkers(cand)
		if len(markers) > 0 && (hasMods || hasConfig) {
			gtnhHits = append(gtnhHits, cand)
		} else if hasMods && hasConfig {
			otherHits = append(otherHits, cand)
		}
	}

	// 1. Prism / MultiMC 实例外层目录 -> .minecraft 或 minecraft
	if !isMinecraftNamed(dir) {
		checkAndAdd(filepath.Join(dir, ".minecraft"))
		checkAndAdd(filepath.Join(dir, "minecraft"))
	}

	// 2. 启动器根目录下的 .minecraft/versions/<ver> 或当前 .minecraft 下的 versions/<ver>
	versionRoots := []string{filepath.Join(dir, "versions")}
	if !isMinecraftNamed(dir) {
		versionRoots = append(versionRoots, filepath.Join(dir, ".minecraft", "versions"))
	}
	for _, vRoot := range versionRoots {
		entries, err := os.ReadDir(vRoot)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				checkAndAdd(filepath.Join(vRoot, e.Name()))
			}
		}
	}

	// 3. PrismLauncher / MultiMC 根目录下的 instances/<name>/.minecraft
	if entries, err := os.ReadDir(filepath.Join(dir, "instances")); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			instDir := filepath.Join(dir, "instances", e.Name())
			checkAndAdd(filepath.Join(instDir, ".minecraft"))
			checkAndAdd(filepath.Join(instDir, "minecraft"))
		}
	}

	sort.Strings(gtnhHits)
	sort.Strings(otherHits)
	return dedupPaths(append(gtnhHits, otherHits...))
}

func classifyLayout(dir string) string {
	base := strings.ToLower(filepath.Base(dir))
	parent := filepath.Dir(dir)
	parentBase := strings.ToLower(filepath.Base(parent))

	switch {
	case base == ".minecraft":
		if fileExists(filepath.Join(parent, "mmc-pack.json")) || fileExists(filepath.Join(parent, "instance.cfg")) {
			return "Prism/MultiMC 实例 (.minecraft)"
		}
		return "标准 .minecraft 目录"
	case base == "minecraft" && (fileExists(filepath.Join(parent, "mmc-pack.json")) || fileExists(filepath.Join(parent, "instance.cfg"))):
		return "Prism/MultiMC 实例 (minecraft)"
	case parentBase == "versions":
		return "PCL2/HMCL 版本隔离目录"
	default:
		return ""
	}
}

func isMinecraftNamed(dir string) bool {
	base := strings.ToLower(filepath.Base(dir))
	return base == ".minecraft" || base == "minecraft"
}

func checkDirWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".yagp-writecheck-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func limitSlice(in []string, max int) []string {
	if len(in) <= max {
		return in
	}
	return in[:max]
}

func normKey(p string) string {
	if filepath.Separator == '\\' {
		return strings.ToLower(p)
	}
	return p
}

func dedupPaths(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, p := range in {
		k := normKey(p)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, p)
	}
	return out
}
