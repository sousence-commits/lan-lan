//go:build !windows && !darwin

package main

import "errors"

// openFileDialog 其余平台暂不支持原生选件框（本工具主要面向 Windows / macOS）。
func openFileDialog(title string) (string, error) {
	return "", errors.New("该平台暂不支持原生文件选择框")
}
