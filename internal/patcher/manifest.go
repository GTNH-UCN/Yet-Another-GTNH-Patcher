package patcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// validateManifest 在下载及清理前验证完整 v2 快照，至少包含一个 Mod 文件。
func validateManifest(manifest *PatchManifest) error {
	if manifest.SchemaVersion != 2 {
		return fmt.Errorf("不支持的补丁清单版本: %d", manifest.SchemaVersion)
	}
	if len(manifest.Files) == 0 {
		return fmt.Errorf("补丁清单不包含任何文件，拒绝同步和清理")
	}
	entries := make([]archiveEntry, 0, len(manifest.Files)+len(manifest.Directories))
	mods := 0
	for _, file := range manifest.Files {
		if err := validatePortablePath(file.Path); err != nil {
			return err
		}
		if err := rejectManagementPath(file.Path); err != nil {
			return err
		}
		if !isPatchPayload(file.Path, false) {
			return fmt.Errorf("补丁文件不在允许范围: %s", file.Path)
		}
		if strings.HasPrefix(file.Path, "mods/") {
			mods++
		}
		if !isHexDigest(file.SHA256, 32) {
			return fmt.Errorf("补丁文件缺少有效 SHA-256: %s", file.Path)
		}
		if file.Size < 0 {
			return fmt.Errorf("补丁文件大小不能为负: %s", file.Path)
		}
		if file.Size == 0 {
			empty := sha256.Sum256(nil)
			if !strings.EqualFold(file.SHA256, hex.EncodeToString(empty[:])) {
				return fmt.Errorf("零大小与 SHA-256 不一致: %s", file.Path)
			}
		}
		entries = append(entries, archiveEntry{relPath: file.Path})
	}
	if mods == 0 {
		return fmt.Errorf("完整清单没有 Mod 文件，拒绝清空 mods")
	}
	for _, dir := range manifest.Directories {
		if err := validatePortablePath(dir); err != nil {
			return err
		}
		if err := rejectManagementPath(dir); err != nil {
			return err
		}
		if !isPatchPayload(dir, true) {
			return fmt.Errorf("补丁目录不在允许范围: %s", dir)
		}
		entries = append(entries, archiveEntry{relPath: dir, isDir: true})
	}
	return validateArchivePaths(entries)
}

// 检查和应用使用相同的真实路径约束，包括由目录链接造成的隐式父目录冲突。
func (r *instanceRoot) validateTargets(ctx context.Context, manifest *PatchManifest) error {
	entries := make([]archiveEntry, 0, len(manifest.Files)+len(manifest.Directories))
	add := func(name string, isDir bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		resolved, err := payloadTarget(r, name)
		if err != nil {
			return err
		}
		entries = append(entries, archiveEntry{relPath: filepath.ToSlash(resolved), isDir: isDir})
		return nil
	}
	for _, f := range manifest.Files {
		if err := add(f.Path, false); err != nil {
			return err
		}
	}
	for _, dir := range manifest.Directories {
		if err := add(dir, true); err != nil {
			return err
		}
	}
	return validateArchivePaths(entries)
}

// Windows 会把保留名称、尾随空格和句点解释为特殊路径，所有平台统一拒绝。
func isWindowsPathSegment(segment string) bool {
	if segment == "" || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") || strings.ContainsAny(segment, `\:<>"|?*`) {
		return false
	}
	for _, char := range segment {
		if char < 32 || char == 127 {
			return false
		}
	}
	base := strings.ToUpper(strings.TrimRight(strings.SplitN(segment, ".", 2)[0], " "))
	switch base {
	case "CON", "CONIN$", "CONOUT$", "PRN", "AUX", "NUL", "COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
		return false
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return false
	}
	return true
}

func isHexDigest(value string, bytes int) bool {
	if len(value) != bytes*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// patchRoots 是完整清单的业务写入范围；汉化不使用此限制。
var patchRoots = map[string]struct{}{"mods": {}, "config": {}, "scripts": {}, "resources": {}, "resourcepacks": {}, "shaderpacks": {}}

func validatePortablePath(rel string) error {
	if !utf8.ValidString(rel) {
		return fmt.Errorf("文件路径不是有效的 UTF-8: %q", rel)
	}
	if err := validateRelPath(rel); err != nil {
		return err
	}
	if path.Clean(rel) != rel || strings.ContainsRune(rel, '\\') {
		return fmt.Errorf("补丁路径必须是规范的相对路径: %s", rel)
	}
	for _, segment := range strings.Split(rel, "/") {
		if !isWindowsPathSegment(segment) {
			return fmt.Errorf("补丁路径不兼容 Windows: %s", rel)
		}
	}
	return nil
}

func isPatchPayload(rel string, isDir bool) bool {
	parts := strings.SplitN(rel, "/", 2)
	if _, ok := patchRoots[parts[0]]; !ok {
		return false
	}
	if len(parts) == 1 {
		return isDir
	}
	return true
}

func validateArchivePaths(entries []archiveEntry) error {
	type pathEntry struct {
		name      string
		directory bool
	}
	paths := make(map[string]pathEntry, len(entries))
	explicit := make(map[string]bool, len(entries))
	for _, entry := range entries {
		key := strings.ToLower(entry.relPath)
		if explicit[key] {
			return fmt.Errorf("补丁存在重复或大小写冲突路径: %s", entry.relPath)
		}
		explicit[key] = true
		for rel, directory := entry.relPath, entry.isDir; rel != "."; rel, directory = path.Dir(rel), true {
			key := strings.ToLower(rel)
			current := pathEntry{name: rel, directory: directory}
			if previous, exists := paths[key]; exists && previous != current {
				return fmt.Errorf("补丁大小写或文件与目录路径冲突: %s 与 %s", previous.name, rel)
			}
			paths[key] = current
		}
	}
	return nil
}
