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
// 发布清单只管理 mods/config；路径在 Windows 上也必须唯一，避免写入同一目标。
func validateReleaseManifest(manifest *PatchManifest) error {
	if strings.TrimSpace(manifest.Version) == "" {
		return fmt.Errorf("补丁清单缺少版本号")
	}
	if len(manifest.Files) == 0 {
		return fmt.Errorf("补丁清单不包含任何文件，拒绝同步和清理")
	}
	paths := make(map[string]struct{}, len(manifest.Files))
	modCount := 0
	for _, file := range manifest.Files {
		rel := file.Path
		if err := validateRelPath(rel); err != nil {
			return err
		}
		if path.Clean(rel) != rel || strings.ContainsRune(rel, '\\') {
			return fmt.Errorf("补丁清单路径必须是规范的相对路径: %s", rel)
		}
		for _, segment := range strings.Split(rel, "/") {
			if !isWindowsPathSegment(segment) {
				return fmt.Errorf("补丁清单路径不兼容 Windows: %s", rel)
			}
		}
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 || parts[1] == "" || (parts[0] != "mods" && parts[0] != "config") {
			return fmt.Errorf("补丁清单只能包含 mods/config 文件: %s", rel)
		}
		if parts[0] == "mods" {
			if _, ok := extractManagedModName(rel); !ok {
				return fmt.Errorf("远端 Mod 不符合 __yagp__.jar 后缀规则: %s", rel)
			}
			modCount++
		}
		key := strings.ToLower(rel)
		if _, exists := paths[key]; exists {
			return fmt.Errorf("补丁清单存在重复或大小写冲突路径: %s", rel)
		}
		paths[key] = struct{}{}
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
	if modCount == 0 {
		return fmt.Errorf("补丁清单至少需要一个受管 Mod，拒绝清空模组集合")
	}
	for rel := range paths {
		for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
			if _, exists := paths[parent]; exists {
				return fmt.Errorf("补丁清单中的文件与目录路径冲突: %s", rel)
			}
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
