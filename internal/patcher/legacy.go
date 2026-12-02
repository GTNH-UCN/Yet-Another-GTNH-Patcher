package patcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// legacyModNames 的键严格限定可接管的旧文件，值指定匹配受管替代版本的稳定名称前缀。
var legacyModNames = map[string]string{
	"TwistSpaceTechnology-0.8.5.jar":              "TwistSpaceTechnology-",
	"ysmu-3.1.jar":                                "ysmu-",
	"pico8-0.4.1.jar":                             "pico8-",
	"gtnhplanner-0.2.0-beta.3.jar":                "gtnhplanner-",
	"flamechunk-1.0.1.jar":                        "flamechunk-",
	"neb-1.0.4-1.7.10.jar":                        "neb-",
	"ae2thing-1.4.3.jar":                          "ae2thing-",
	"programmablehatches-0.2.1p11.jar":            "programmablehatches-",
	"spark-1.10.19-forge1710.jar":                 "spark-",
	"minopp-1.2.3.jar":                            "minopp-",
	"functionalstorage-1.2.5.jar":                 "functionalstorage-",
	"worldedit-1.0.2.jar":                         "worldedit-",
	"neiguess-1.2.2.jar":                          "neiguess-",
	"EZMiner-6.6.jar":                             "EZMiner-",
	"ae2_auto_pattern_upload-1.1.3-gtnh2.9.0.jar": "ae2_auto_pattern_upload-",
	"appliedcooking-1.9-gtnh.jar":                 "appliedcooking-",
	"OmniOcularUnofficial-v1.7.2.jar":             "OmniOcularUnofficial-",
	"bqext-0.2.5.jar":                             "bqext-",
	"G-Ray-0.1.0.jar":                             "G-Ray-",
	"World-Tooltips-1.7.10-1.2.3-79.jar":          "World-Tooltips-",
	"trashslot-mc1.7.10-1.0.31.jar":               "trashslot-mc1.7.10-",
	"vmtweak-v0.0.5-GTNH290-rc2.jar":              "vmtweak-",
	"msbf-v1.0.jar":                               "msbf-",
	"jmsync-build-5-main.1+32e22c89d4.jar":        "jmsync-build-",
}

// legacyReplacements 在下载前为每个已确认旧模组确定唯一的远端受管替代文件。
// 替代文件允许版本变化；缺失或同时发布多个候选版本时拒绝接管，避免猜测应安装的模组。
func legacyReplacements(confirmedNames, remoteManagedNames []string) (map[string]string, error) {
	remote := make(map[string]struct{}, len(remoteManagedNames))
	for _, name := range remoteManagedNames {
		remote[name] = struct{}{}
	}
	replacements := make(map[string]string, len(confirmedNames))
	for _, name := range confirmedNames {
		stem, ok := legacyModNames[name]
		if !ok {
			return nil, fmt.Errorf("拒绝删除不在旧模组名单中的文件: %s", name)
		}
		if _, ok := replacements[name]; ok {
			continue
		}
		for candidate := range remote {
			if _, ok := extractManagedModName("mods/" + candidate); !ok || !strings.HasPrefix(candidate, stem) || strings.ContainsAny(candidate, `/\`) {
				continue
			}
			version := strings.TrimSuffix(strings.TrimPrefix(candidate, stem), ManagedSuffix)
			version = strings.TrimPrefix(version, "v")
			if version == "" || version[0] < '0' || version[0] > '9' {
				continue
			}
			if replacements[name] != "" {
				return nil, fmt.Errorf("旧模组 %s 存在多个远端受管替代版本，拒绝接管", name)
			}
			replacements[name] = candidate
		}
		if replacements[name] == "" {
			return nil, fmt.Errorf("旧模组 %s 缺少远端受管替代文件", name)
		}
	}
	return replacements, nil
}

// DetectLegacyMods 检测游戏目录直属 mods 中可接管的旧模组，返回排序后的完整文件名。
// 不跟随文件符号链接；允许 mods 指向实例内部目录，拒绝越出实例的链接。
func DetectLegacyMods(gameDir string) ([]string, error) {
	mods, err := openLegacyModsRoot(gameDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer mods.Close()

	var names []string
	for name := range legacyModNames {
		info, err := mods.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("检查旧模组 %s 失败: %w", name, err)
		}
		if info.Mode().IsRegular() {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// RemoveLegacyMods 在同步成功后删除用户确认的旧模组，返回实际已删除的文件名。
// 删除前完整核对允许名单及远端受管替代文件；调用方负责先完成替代文件的下载和内容校验。
// 取消或删除失败时立即停止，错误返回值同时保留此前已删除的清单。
func RemoveLegacyMods(ctx context.Context, gameDir string, confirmedNames, remoteManagedNames []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(confirmedNames) == 0 {
		return nil, nil
	}
	replacements, err := legacyReplacements(confirmedNames, remoteManagedNames)
	if err != nil {
		return nil, err
	}

	game, err := openInstanceRoot(gameDir)
	if err != nil {
		return nil, err
	}
	defer game.root.Close()
	game.modPatch = true
	resolvedMods, err := game.resolve("mods")
	if err != nil {
		return nil, err
	}
	mods, err := game.root.OpenRoot(resolvedMods)
	if err != nil {
		return nil, err
	}
	defer mods.Close()
	removals, err := game.removalEntries(confirmedNames)
	if err != nil {
		return nil, err
	}

	var pending []string
	for name, replacementName := range replacements {
		replacementPath := "mods/" + replacementName
		if err := game.checkRemovalDependency(replacementPath, removals); err != nil {
			return nil, err
		}
		replacement, err := game.stat(replacementPath)
		if err != nil {
			return nil, fmt.Errorf("检查旧模组 %s 的受管替代文件失败: %w", name, err)
		}
		if !replacement.Mode().IsRegular() {
			return nil, fmt.Errorf("旧模组 %s 的受管替代文件不是普通文件", name)
		}
		info, err := mods.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("检查待删除旧模组 %s 失败: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("拒绝删除非普通旧模组文件: %s", name)
		}
		if info.Mode().Perm()&0222 == 0 {
			return nil, fmt.Errorf("待删除旧模组为只读: %s", name)
		}
		pending = append(pending, name)
	}
	sort.Strings(pending)

	var removed []string
	for _, name := range pending {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		// 确认后文件可能已被外部进程替换，删除前再次拒绝符号链接及目录。
		info, err := mods.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, fmt.Errorf("重新检查旧模组 %s 失败: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return removed, fmt.Errorf("旧模组 %s 已变为非普通文件，停止删除", name)
		}
		if info.Mode().Perm()&0222 == 0 {
			return removed, fmt.Errorf("待删除旧模组为只读: %s", name)
		}
		if err := mods.Remove(name); err != nil {
			return removed, fmt.Errorf("删除旧模组 %s 失败: %w", name, err)
		}
		removed = append(removed, name)
	}
	return removed, nil
}

func openLegacyModsRoot(gameDir string) (*os.Root, error) {
	game, err := openInstanceRoot(gameDir)
	if err != nil {
		return nil, err
	}
	defer game.root.Close()
	game.modPatch = true
	resolved, err := game.resolve("mods")
	if err != nil {
		return nil, err
	}
	return game.root.OpenRoot(resolved)
}
