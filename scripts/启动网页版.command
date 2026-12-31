#!/bin/bash
# ============================================
#  局域网通信 · 网页版 · Mac 启动脚本
#  双击即可：启动后台服务 + 自动打开浏览器
#  端口被占用时服务会自动顺延，本脚本读取实际端口打开网页
# ============================================

cd "$(dirname "$0")"

PORT=41233

# ---- 找 lanserve 可执行文件（按本机 CPU 架构选择对应二进制） ----
ARCH=$(uname -m)
case "$ARCH" in
    arm64|aarch64) PREFERRED="./lanserve-arm64" ;;
    x86_64)        PREFERRED="./lanserve-amd64" ;;
    *)             PREFERRED="./lanserve-$ARCH" ;;
esac
BIN=""
for p in "$PREFERRED" "./lanserve" "../app_mac/lanserve-$ARCH" "../app_mac/lanserve" "./build_mac/lanserve" "./build/lanserve"; do
    if [ -f "$p" ]; then BIN="$p"; break; fi
done
if [ -z "$BIN" ]; then
    echo "========================================"
    echo "  未找到 lanserve，请先运行根目录的 build.command 编译"
    echo "========================================"
    echo ""
    echo "按任意键退出..."
    read -n1
    exit 1
fi

# ---- 找 web 目录 ----
BIN_DIR_TMP=$(cd "$(dirname "$BIN")" && pwd)
WEB=""
for p in "./web" "$BIN_DIR_TMP/web" "../web" "../app_mac/web"; do
    if [ -d "$p" ]; then WEB="$p"; break; fi
done

echo "========================================"
echo "  局域网通信 · 网页版"
echo "========================================"
echo ""
echo "  程序: $BIN"
echo "  网页: ${WEB:-(程序同级 web/)}"
echo "  起始端口: $PORT (被占用时自动顺延)"
echo ""
echo "正在启动服务..."
echo ""

BIN_ABS=$(cd "$(dirname "$BIN")" && pwd)/$(basename "$BIN")
LOG_FILE=$(mktemp /tmp/lanserve.XXXXXX)

# 后台启动服务，把输出写到临时日志以便读取实际端口
if [ -n "$WEB" ]; then
    BIN_DIR=$(cd "$(dirname "$BIN")" && pwd)
    WEB_ABS=$(cd "$WEB" && pwd)
    if [ "$WEB_ABS" != "$BIN_DIR/web" ]; then
        "$BIN_ABS" --port "$PORT" --web "$WEB_ABS" >"$LOG_FILE" 2>&1 &
    else
        "$BIN_ABS" --port "$PORT" >"$LOG_FILE" 2>&1 &
    fi
else
    "$BIN_ABS" --port "$PORT" >"$LOG_FILE" 2>&1 &
fi
SERVER_PID=$!

# 等待服务输出实际端口（最多 5 秒）
ACTUAL_PORT=""
for i in $(seq 1 50); do
    ACTUAL_PORT=$(sed -n 's/^LANSERVE_PORT=//p' "$LOG_FILE" | head -1)
    if [ -n "$ACTUAL_PORT" ]; then break; fi
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then break; fi
    sleep 0.1
done

if [ -z "$ACTUAL_PORT" ]; then
    echo "========================================"
    echo "  服务启动失败"
    echo "========================================"
    cat "$LOG_FILE"
    rm -f "$LOG_FILE"
    echo ""
    echo "按任意键退出..."
    read -n1
    exit 1
fi

grep -v '^LANSERVE_PORT=' "$LOG_FILE" || true

URL="http://localhost:$ACTUAL_PORT/"

# 等 HTTP 真正可访问（最多 5 秒），避免浏览器打开空白错误页
for i in $(seq 1 50); do
    if curl -s -o /dev/null --max-time 1 "$URL" 2>/dev/null; then break; fi
    sleep 0.1
done

# 打开浏览器：先走系统默认（open），失败再按常见浏览器逐个尝试
OPENED=0
if open "$URL" >/dev/null 2>&1; then
    OPENED=1
fi
if [ "$OPENED" -eq 0 ]; then
    for APP in "Google Chrome" "Safari" "Microsoft Edge" "Firefox" "Arc" "Brave Browser"; do
        if [ -d "/Applications/$APP.app" ] && open -a "$APP" "$URL" >/dev/null 2>&1; then
            OPENED=1
            break
        fi
    done
fi
# 顺手把地址复制到剪贴板，手动粘贴即可打开
printf '%s' "$URL" | pbcopy 2>/dev/null || true

echo "========================================"
echo "  服务已启动 (PID: $SERVER_PID)"
echo "========================================"
echo ""
if [ "$OPENED" -eq 1 ]; then
    echo "浏览器已打开 $URL"
else
    echo "未能自动打开浏览器，请手动在浏览器访问: $URL"
    echo "（地址已复制到剪贴板，直接粘贴即可）"
fi
echo ""
echo "提示："
echo "  · 两台电脑都运行本程序后会自动互相发现"
echo "  · 左侧选择朋友即可聊天 / 拖拽文件发送"
echo "  · 收到文件时可在弹窗里选择保存位置；聊天记录自动保存在本地"
echo "  · 关闭此窗口即可停止服务"
echo ""

# 前台等待（关闭终端窗口时自动停止服务）
wait $SERVER_PID
rm -f "$LOG_FILE"
