package main

import "errors"

// errUserCancelled 表示用户在原生文件选择框中主动取消（不是故障）。
var errUserCancelled = errors.New("用户取消了文件选择")
