//go:build !windows

package gamedir

import "path/filepath"

// ResolveExistingPath 解析现存路径的真实位置，遵循当前系统的链接语义。
func ResolveExistingPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
