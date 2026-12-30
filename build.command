#!/bin/bash
# ============================================
#  macOS 一键构建：build_mac/ + app_mac/
# ============================================
cd "$(dirname "$0")"

echo "========================================"
echo "  macOS 构建"
echo "  构建目录: build_mac/"
echo "  交付目录: app_mac/"
echo "========================================"

cmake -S . -B build_mac -DCMAKE_BUILD_TYPE=Release || exit 1
cmake --build build_mac -j$(sysctl -n hw.ncpu) || exit 1

echo ""
echo "构建完成，双击 app_mac/启动网页版.command 即可运行"
