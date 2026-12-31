@echo off
chcp 936 >nul
cd /d "%~dp0"
echo ============================================
echo   Windows 构建（Go）
echo   交付目录: app_window\
echo ============================================

where go >nul 2>nul || (
    echo 未找到 Go 编译器，请先安装 Go: https://go.dev/dl/
    exit /b 1
)

echo 编译 lanserve.exe ...
cd go
go build -trimpath -ldflags "-s -w" -o ..\app_window\lanserve.exe ./cmd/lanserve || exit /b 1
cd ..

echo 同步网页静态资源 ...
if exist app_window\web rd /s /q app_window\web
xcopy web app_window\web /e /i /y /q >nul || exit /b 1

echo Syncing launcher scripts...
copy /y scripts\*.bat app_window\ >nul

echo.
echo 构建完成，双击 app_window\启动网页版.bat 即可运行