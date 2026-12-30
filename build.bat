@echo off
chcp 65001 >nul
cd /d "%~dp0"
echo ============================================
echo   Windows 构建
echo   构建目录: build_window\
echo   交付目录: app_window\
echo ============================================

cmake -S . -B build_window || exit /b 1
cmake --build build_window --config Release --target lanserve || exit /b 1

echo.
echo 构建完成，双击 app_window\启动网页版.bat 即可运行
