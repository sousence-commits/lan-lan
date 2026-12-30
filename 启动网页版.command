#!/bin/bash
# ============================================
#  局域网通信 · 网页版 · Mac 启动脚本
#  双击即可：启动后台服务 + 自动打开浏览器
# ============================================

cd "$(dirname "$0")"

PORT=41233

# ---- 找 lanserve 可执行文件 ----
BIN=""
for p in "./lanserve" "./build/lanserve" "./build/Release/lanserve" "./网页版/lanserve"; do
    if [ -f "$p" ]; then BIN="$p"; break; fi
done

# ---- 找 web 目录 ----
WEB=""
for p in "./web" "./网页版/web" "./build/web"; do
    if [ -d "$p" ]; then WEB="$p"; break; fi
done

# ---- 未找到可执行文件：提示编译 ----
if [ -z "$BIN" ]; then
    echo "========================================"
    echo "  未找到 lanserve，请先编译"
    echo "========================================"
    echo ""
    echo "  1. 安装 cmake（如未装）："
    echo "     brew install cmake"
    echo ""
    echo "  2. 编译："
    echo "     cmake -S . -B build -DCMAKE_BUILD_TYPE=Release"
    echo "     cmake --build build -j\$(sysctl -n hw.ncpu)"
    echo ""
    echo "  3. 编译完成后重新双击本脚本即可"
    echo ""
    echo "按任意键退出..."
    read -n1
    exit 1
fi

echo "========================================"
echo "  局域网通信 · 网页版"
echo "========================================"
echo ""
echo "  程序: $BIN"
echo "  网页: ${WEB:-（程序同级 web/）}"
echo "  端口: $PORT"
echo ""
echo "正在启动服务..."
echo ""

# 组装参数
ARGS="--port $PORT"
if [ -n "$WEB" ]; then
    # 如果 web/ 不在程序同级目录，用 --web 显式指定
    BIN_DIR=$(cd "$(dirname "$BIN")" && pwd)
    if [ "$(cd "$WEB" && pwd)" != "$BIN_DIR/web" ]; then
        ARGS="$ARGS --web $WEB"
    fi
fi

# 后台启动服务
"$BIN" $ARGS &
SERVER_PID=$!

# 等待服务就绪
sleep 1

# 用默认浏览器打开
open "http://localhost:$PORT/"

echo "========================================"
echo "  服务已启动 (PID: $SERVER_PID)"
echo "  浏览器已打开 http://localhost:$PORT/"
echo "========================================"
echo ""
echo "提示："
echo "  · 两台电脑都运行本程序后会自动互相发现"
echo "  · 左侧选择节点即可聊天 / 拖拽文件发送"
echo "  · 关闭此窗口即可停止服务"
echo ""

# 前台等待（关闭终端窗口时自动停止服务）
wait $SERVER_PID