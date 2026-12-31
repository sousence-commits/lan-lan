//go:build darwin

package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// openFileDialog 弹出 macOS 原生文件选择框（osascript AppleScript choose file），阻塞直到用户选定或取消。
// 返回所选文件的 POSIX 路径；用户取消返回 errUserCancelled。
func openFileDialog(title string) (string, error) {
	script := `POSIX path of (choose file with prompt "` + title + `")`
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("osascript", "-e", script)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// 用户取消：AppleScript 错误号 -128（提示语随系统语言变化，按错误号/关键词匹配）
		low := strings.ToLower(stderr.String())
		if strings.Contains(low, "-128") || strings.Contains(low, "cancel") || strings.Contains(low, "取消") {
			return "", errUserCancelled
		}
		return "", fmt.Errorf("打开文件选择框失败：%s", strings.TrimSpace(stderr.String()))
	}
	path := strings.TrimSpace(stdout.String())
	if path == "" {
		return "", errUserCancelled
	}
	return path, nil
}
