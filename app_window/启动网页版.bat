@echo off
setlocal
chcp 936 >nul
title 局域网通信（网页版）
echo ============================================
echo   局域网通信 · 网页版
echo ============================================
echo.
echo 正在启动本地服务...（端口被占用时会自动顺延）
echo.

rem 以本脚本所在目录为工作目录，lanserve.exe 自动读取同级的 web/ 目录
cd /d "%~dp0"

set PORT_FILE=%~dp0.lanserve.port
if exist "%PORT_FILE%" del "%PORT_FILE%"

rem 后台启动服务（窗口保留日志）
start "局域网通信服务" "%~dp0lanserve.exe" --port 41233

rem 等待服务把实际端口写入 .lanserve.port（最多 10 秒）
set ACTUAL_PORT=41233
for /L %%i in (1,1,50) do (
    if exist "%PORT_FILE%" (
        set /p ACTUAL_PORT=<"%PORT_FILE%"
        goto :gotport
    )
    timeout /t 1 /nobreak >nul
)

:gotport
echo 服务端口: %ACTUAL_PORT%
start "" "http://localhost:%ACTUAL_PORT%/"

echo.
echo 网页已在浏览器中打开。
echo 提示：
echo   - 两台电脑都运行本程序后，会自动互相发现。
echo   - 左侧选择朋友即可聊天 / 拖拽文件发送。
echo   - 收到文件时可在弹窗里选择保存位置；聊天记录自动保存在本地。
echo   - 关闭本服务窗口即可退出。
echo.
pause
