//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// openFileDialog 弹出 Windows 原生文件选择框（PowerShell + .NET WinForms），阻塞直到用户选定或取消。
// 返回所选文件完整路径；用户取消返回 errUserCancelled。
// 纯 Go 实现（调用系统自带 powershell，无需 CGO / 额外工具链）。
func openFileDialog(title string) (string, error) {
	script := `
Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = "` + title + `"
$d.Filter = "所有文件 (*.*)|*.*"
$null = $d.ShowDialog()
if ($d.FileName) { Write-Output $d.FileName }
`
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("打开文件选择框失败：%s", strings.TrimSpace(stderr.String()))
	}
	// 用户取消：FileName 为空 => 无输出、退出码 0。取最后一行非空内容作为路径（防额外输出）。
	var path string
	lines := strings.Split(stdout.String(), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			path = t
			break
		}
	}
	if path == "" {
		return "", errUserCancelled
	}
	return path, nil
}
