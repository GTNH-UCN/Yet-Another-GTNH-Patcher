package patcher

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// validateReleaseManifest 在任何下载或清理前校验 Release 的完整文件清单。
// 三种补丁模式共用六个目录范围；路径在 Windows 上也必须唯一，避免写入同一目标。
func validateReleaseManifest(manifest *PatchManifest) error {
	if strings.TrimSpace(manifest.Version) == "" {
		return fmt.Errorf("补丁清单缺少版本号")
	}
	if len(manifest.Files) == 0 {
		return fmt.Errorf("补丁清单不包含任何文件，拒绝同步和清理")
	}
	if err := validatePatchPaths(manifest.Files); err != nil {
		return err
	}
	for _, file := range manifest.Files {
		rel := file.Path
		if !isHexDigest(file.SHA256, 32) {
			return fmt.Errorf("补丁文件缺少有效的 SHA-256: %s", rel)
		}
		if file.GitSHA != "" && !isHexDigest(file.GitSHA, 20) {
			return fmt.Errorf("补丁文件的 Git Blob SHA-1 无效: %s", rel)
		}
		if file.Size < 0 {
			return fmt.Errorf("补丁文件大小不能为负数: %s", rel)
		}
		if file.Size == 0 {
			emptyDigest := sha256.Sum256(nil)
			if !strings.EqualFold(file.SHA256, hex.EncodeToString(emptyDigest[:])) {
				return fmt.Errorf("补丁文件的零大小与 SHA-256 不一致: %s", rel)
			}
		}
		u, err := url.Parse(file.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" {
			return fmt.Errorf("补丁文件缺少有效的 HTTP(S) 下载地址: %s", rel)
		}
	}
	return nil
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
	base := strings.ToUpper(strings.SplitN(segment, ".", 2)[0])
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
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

// patchRoots 是三种 Mod 补丁分发模式共同的业务写入范围；汉化不使用此限制。
var patchRoots = map[string]struct{}{"mods": {}, "config": {}, "scripts": {}, "resources": {}, "resourcepacks": {}, "shaderpacks": {}}

func validatePortablePath(rel string) error {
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
	if parts[0] == "mods" {
		if isDir {
			return false
		}
		_, ok := extractManagedModName(rel)
		return ok
	}
	return true
}

func validatePatchPaths(files []PatchManifestFile) error {
	if len(files) == 0 {
		return fmt.Errorf("补丁不包含任何文件，拒绝同步")
	}
	entries := make([]archiveEntry, 0, len(files))
	for _, file := range files {
		if err := validatePortablePath(file.Path); err != nil {
			return err
		}
		if !isPatchPayload(file.Path, false) {
			return fmt.Errorf("补丁文件不在允许范围或不符合受管命名: %s", file.Path)
		}
		entries = append(entries, archiveEntry{relPath: file.Path})
	}
	return validateArchivePaths(entries)
}

func validateArchivePaths(entries []archiveEntry) error {
	paths := make(map[string]bool, len(entries))
	for _, entry := range entries {
		key := strings.ToLower(entry.relPath)
		if _, exists := paths[key]; exists {
			return fmt.Errorf("补丁存在重复或大小写冲突路径: %s", entry.relPath)
		}
		paths[key] = entry.isDir
	}
	for rel := range paths {
		for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
			if isDir, exists := paths[parent]; exists && !isDir {
				return fmt.Errorf("补丁文件与目录路径冲突: %s", rel)
			}
		}
	}
	return nil
}
