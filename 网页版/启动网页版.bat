@echo off
chcp 936 >nul
title 局域网通信（网页版）
echo ============================================
echo   局域网通信 · 网页版
echo ============================================
echo.
echo 正在启动本地服务...（首次启动约 1 秒）
echo.

rem 以本脚本所在目录为工作目录，lanserve.exe 自动读取同级的 web/ 目录
cd /d "%~dp0"

rem 后台启动服务（窗口保留日志）
start "局域网通信服务" lanserve.exe --port 41233

rem 稍等片刻让服务就绪，再用默认浏览器打开网页
timeout /t 1 /nobreak >nul
start "" "http://localhost:41233/"

echo.
echo 网页已在浏览器中打开。
echo 提示：
echo   - 两台电脑都运行本程序后，会自动互相发现。
echo   - 左侧选择节点即可聊天 / 拖拽文件发送。
echo   - 关闭本服务窗口即可退出。
echo.
pause