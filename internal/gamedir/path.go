package gamedir

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveTarget 将实例相对路径解析为真实目标的根内相对路径。
// rootPath 必须是已解析符号链接的绝对实例目录；不存在的尾部路径允许后续创建。
// followFinal 为 false 时只解析父目录，供删除目录项而非链接目标使用。
// 调用方仍须通过 os.Root 操作返回路径，以约束解析后发生的目录替换。
func ResolveTarget(rootPath, rel string, followFinal bool) (string, error) {
	rel = filepath.FromSlash(rel)
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("拒绝实例外路径: %s", rel)
	}
	target := filepath.Join(rootPath, rel)
	var suffix []string
	if !followFinal && filepath.Clean(rel) != "." {
		suffix = append(suffix, filepath.Base(target))
		target = filepath.Dir(target)
	}
	for {
		_, err := os.Lstat(target)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("检查目标 %s 失败: %w", rel, err)
		}
		parent := filepath.Dir(target)
		if parent == target {
			return "", fmt.Errorf("实例根目录不存在: %s", rootPath)
		}
		suffix = append(suffix, filepath.Base(target))
		target = parent
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("解析目标链接 %s 失败: %w", rel, err)
	}
	if len(suffix) > 0 {
		info, err := os.Stat(resolved)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("目标 %s 的父路径不是目录: %s", rel, resolved)
		}
	}
	for i := len(suffix) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, suffix[i])
	}
	result, err := filepath.Rel(rootPath, resolved)
	if err != nil || result == ".." || strings.HasPrefix(result, ".."+string(filepath.Separator)) || filepath.IsAbs(result) {
		return "", fmt.Errorf("目标 %s 的链接越出游戏实例目录", rel)
	}
	return result, nil
}
