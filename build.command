#!/bin/bash
# ============================================
#  macOS 一键构建（Go）
#  产出: app_mac/lanserve-amd64 + lanserve-arm64 + web/
#  启动脚本按本机架构自动选择对应二进制
# ============================================
cd "$(dirname "$0")"

echo "========================================"
echo "  macOS 构建（Go）"
echo "  交付目录: app_mac/"
echo "========================================"

command -v go >/dev/null 2>&1 || { echo "未找到 Go，请先安装: https://go.dev/dl/"; exit 1; }

cd go || exit 1

echo "编译 amd64 ..."
GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o ../app_mac/lanserve-amd64 ./cmd/lanserve || exit 1

echo "编译 arm64 ..."
GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o ../app_mac/lanserve-arm64 ./cmd/lanserve || exit 1

cd ..

echo "同步网页静态资源 ..."
rm -rf app_mac/web
cp -R web app_mac/web

echo "同步启动脚本 ..."
cp scripts/*.command app_mac/ || exit 1

echo "确保启动脚本可执行 ..."
chmod +x app_mac/*.command

echo ""
echo "构建完成，双击 app_mac/启动网页版.command 即可运行"