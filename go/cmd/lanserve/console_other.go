//go:build !windows

package main

// setConsoleUTF8 POSIX 下终端默认 UTF-8，无需处理
func setConsoleUTF8() {}