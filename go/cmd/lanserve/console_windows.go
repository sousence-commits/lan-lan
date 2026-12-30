//go:build windows

package main

import "syscall"

// setConsoleUTF8 把控制台输出切到 UTF-8（避免 GBK 代码页下中文乱码）
func setConsoleUTF8() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setConsoleOutputCP := kernel32.NewProc("SetConsoleOutputCP")
	setConsoleOutputCP.Call(65001)
}