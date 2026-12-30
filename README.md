# LanChat - 局域网通信工具

类飞鸽传书（IP Messenger）的局域网即时通信工具，支持文字聊天和高速文件传输。

> **最新推荐方式**：改用「网页版」——程序只起一个后台服务，界面用浏览器打开网页。
> 彻底去掉 Qt 依赖，编译更稳、传输不受影响。详见下方「网页版」章节。
> 旧的 Qt GUI 版本仍在 `src/gui/` 与 `release/` 中保留（因 Qt 工具链问题已弃用）。

## 功能特性

- **跨平台**：Windows / macOS 均可运行
- **自动发现**：UDP 广播发现局域网内同伴，无需手动配置
- **文字聊天**：QQ 风格气泡界面，实时消息
- **高速文件传输**：并行多流 + 大缓冲，实测可达 126 MB/s（约 1 Gbps）
- **默认头像**：根据用户昵称自动生成确定性头像
- **本机命名**：自动获取计算机名 + 显示 IP 地址
- **网页版（推荐）**：程序只起服务，界面用浏览器，零依赖、免安装

## 网页版（推荐，当前主线）

思路：把「传输引擎」和「界面」彻底拆开。程序只起一个后台服务，界面交给浏览器网页——这样彻底摆脱 Qt 工具链的坑，核心传输依旧走点对点并行多流，速度不受浏览器影响。

```
浏览器（界面）  ←HTTP/SSE→  本机 lanserve 服务  ←点对点TCP并行多流→  其它电脑的服务
```

- 界面：QQ 风格网页（左侧在线节点 / 右侧聊天 + 文件），打开 `http://localhost:41233/`
- 实时推送：SSE（Server-Sent Events），peer 变化 / 聊天 / 文件请求 / 进度 / 完成 即时刷新
- 文件发送：浏览器把文件原始字节 POST 给本机服务 → 服务暂存后调核心 `sendFile` 并行多流发出
- 文件接收：对方发 offer → 网页弹出确认框 → 点「接收」才真正接收（安全）

### 目录

```
网页版/
├── lanserve.exe      后台服务（无需任何 DLL，静态编译）
├── web/              网页静态资源
│   ├── index.html
│   ├── style.css
│   └── app.js
└── 启动网页版.bat     双击即启动服务并自动打开浏览器
```

### 使用

1. 两台电脑都复制 `网页版/` 目录（整个文件夹一起拷过去）。
2. 双击 `启动网页版.bat`（或命令行 `lanserve.exe --port 41233`）。
3. 浏览器自动打开 `http://localhost:41233/`，左侧选择对方节点即可聊天 / 拖拽文件发送。

两台电脑会自动通过 UDP 广播互相发现，无需配置 IP。若同机开两个实例测试发现功能，会因「本机 IP 相同被忽略」而看不到对方（这是核心层设计，属正常）。

### 命令行参数

| 参数 | 说明 | 默认 |
|------|------|------|
| `--port` | 网页 HTTP 端口 | 41233 |
| `--web`  | 网页静态资源目录（exe 同级 `web/` 可省略） | `<exe目录>/web` |
| `--name` | 显示名（默认取计算机名） | 自动 |
| `--recv` | 接收文件保存目录 | 默认下载目录 |

### 网页版构建（MSVC）

```bash
# 配置（Visual Studio 2022 + CMake）
cmake -S . -B web_build -G "Visual Studio 17 2022" -A x64
# 编译
cmake --build web_build --config Release --target lanserve
# 产物：web_build/Release/lanserve.exe（把 web/ 放到它旁边即可运行）
```

MSVC 编译无需附带任何运行时 DLL，比 MinGW/Qt 方案干净得多。中文路径 `局域网通信` 在 MSVC 下可正常处理（用 `src/core/MsvcCompat.h` 垫片解决 `ssize_t` 与 `min/max` 宏问题，不改核心逻辑）。

## 架构

```
src/core/          核心层（纯 C++，零依赖）
  - NetUtils       系统信息、IP 枚举
  - Discovery      UDP 发现协议（广播/应答/心跳/超时）
  - FileTransfer   并行多流文件传输（核心性能模块）
  - LNode          节点门面（发现+消息+文件 统一 API）
  - Protocol       二进制协议定义（大端序）
  - BinBuf         二进制读写工具
  - EventQueue     线程安全事件队列

src/gui/           GUI 层（Qt6 Widgets）
  - MainWindow     主窗口（左联系人 / 右聊天）
  - PeerList       联系人列表（头像+名称+IP+状态）
  - ChatView       聊天面板（气泡+输入栏）
  - Avatar         确定性头像生成器

src/server/        网页版服务端（内置 HTTP/SSE，调用核心层）
  - lanserve       后台服务 + 托管网页 + REST/SSE API
src/test/          端到端测试
  - core_test      文本+200MB 文件传输验证
web/               网页版前端静态资源（index.html/style.css/app.js）
网页版/            交付目录（lanserve.exe + web/ + 启动网页版.bat）
```

## 协议设计

- **发现端口**：UDP 41231（广播 ANNOUNCE / 应答 ANSWER / 心跳 / 超时）
- **服务端口**：TCP 41232（消息通道 + 文件流通道）
- **文件传输**：发送端将文件切分为 N 段（默认 4 段），每段一条 TCP 连接并行传输
- **所有整数**：大端序（网络字节序）
- **字符串格式**：`[u16 长度][UTF-8 内容]`

## 目录结构

```
局域网通信/
├── src/                    源代码
│   ├── core/              核心层（网络、文件传输）
│   ├── gui/               GUI 层（Qt6 Widgets）
│   └── test/              测试代码
├── release/               发布包（可直接运行）
│   ├── lanchat.exe        GUI 主程序
│   ├── core_test.exe      核心测试
│   ├── Qt6Core.dll        Qt 核心库
│   ├── Qt6Gui.dll         Qt GUI 库
│   ├── Qt6Widgets.dll     Qt Widgets 库
│   ├── qwindows.dll       Windows 平台插件
│   ├── libgcc_s_seh-1.dll MinGW 运行时
│   ├── libstdc++-6.dll    C++ 标准库
│   └── libwinpthread-1.dll POSIX 线程库
├── CMakeLists.txt         构建配置
└── README.md              本文档
```

## Windows 使用

**重要**：MinGW/Qt 可执行文件无法从中文路径运行！

### 方法 1：使用启动脚本（推荐）

双击 `启动LanChat.bat`（在工作空间根目录）

脚本会自动从正确位置 `F:\workbuddy\LanChat\` 启动程序。

### 方法 2：直接运行

程序位置：`F:\workbuddy\LanChat\lanchat.exe`

所有依赖 DLL 已放在该目录，可直接运行。

### 为什么不能从工作空间运行？

- 工作空间路径 `F:\workbuddy\局域网通信\` 包含中文字符
- MinGW 编译器和 Qt 运行时无法正确处理中文路径
- 会导致"no Qt platform plugin could be initialized"错误
- 这是 MinGW/Qt 的已知限制，非代码问题

### 构建位置说明

- **源代码**：`F:\workbuddy\局域网通信\src\`（可包含中文，编译器能处理）
- **可执行文件**：`F:\workbuddy\LanChat\`（必须纯英文路径）
- **构建脚本**：`F:\workbuddy\局域网通信\CMakeLists.txt`

## Windows 构建（如需重新编译）

### 依赖

- CMake 3.16+
- MinGW-W64 g++（推荐 13+，需支持 C++17）
- Qt6 6.x（Widgets 模块）

### 构建步骤

```bash
# 1. 设置工具链路径
export CMAKE="D:/Program Files/CMake/bin/cmake.exe"
export MINGW="F:/workbuddy/mingw64"
export QT6="F:/workbuddy/Qt/6.8.3/mingw_64"

# 2. 配置（构建目录使用 ASCII 路径避免中文编码问题）
$CMAKE -S . -B build \
  -G "MinGW Makefiles" \
  -DCMAKE_PREFIX_PATH="$QT6" \
  -DCMAKE_CXX_COMPILER="$MINGW/bin/g++.exe" \
  -DCMAKE_MAKE_PROGRAM="$MINGW/bin/mingw32-make.exe" \
  -DCMAKE_BUILD_TYPE=Release

# 3. 编译
$MINGW/bin/mingw32-make.exe -C build -j4

# 4. 运行
./build/lanchat.exe
```

### 注意事项

- **中文路径问题**：MinGW 的 ld.exe 不认含中文的路径，源码目录和构建目录均建议使用纯 ASCII 路径
- **Qt 入口点**：CMakeLists.txt 中已设置 `qt_no_entrypoint ON` 避免 MinGW `__imp___argc` 链接错误
- **运行时 DLL**：发布时需附带 Qt6Core.dll、Qt6Gui.dll、Qt6Widgets.dll 及 MinGW 运行时（libgcc_s_seh-1.dll、libstdc++-6.dll、libwinpthread-1.dll）

## macOS 构建

```bash
# 安装依赖
brew install cmake qt@6

# 配置与构建
cmake -S . -B build -DCMAKE_BUILD_TYPE=Release
cmake --build build -j$(sysctl -n hw.ncpu)

# 运行
./build/lanchat
```

macOS 下自动使用 Cocoa 平台插件，无需额外配置。

## 性能测试

核心测试 `core_test` 验证端到端功能：

```bash
./build/core_test
```

测试内容：
- 文本消息收发
- 200MB 文件并行传输（4 流）
- 逐字节内容比对

实测结果：200MB 文件约 1.6 秒完成，吞吐 126 MB/s（约 1 Gbps），接近万兆网卡极限。

## 默认配置

| 参数 | 值 | 说明 |
|------|-----|------|
| discPort | 41231 | UDP 发现端口 |
| servicePort | 41232 | TCP 服务端口 |
| parallelStreams | 4 | 文件传输并行流数 |
| chunkSize | 1 MB | 每块传输大小 |
| socketBuffer | 4 MB | Socket 缓冲区 |
| heartbeatSec | 5 | 心跳间隔（秒） |
| peerTimeoutSec | 20 | 节点超时（秒） |

可在 `src/core/Config.h` 中修改。