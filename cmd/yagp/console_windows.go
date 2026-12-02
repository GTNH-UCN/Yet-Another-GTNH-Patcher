//go:build windows

package main

import "golang.org/x/sys/windows"

// initConsoleUTF8 在 Windows 控制台下显式切换到 UTF-8 代码页 (65001)，避免旧版终端中文乱码。
func initConsoleUTF8() {
	_ = windows.SetConsoleCP(65001)
	_ = windows.SetConsoleOutputCP(65001)
}
