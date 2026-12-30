# LanChat - 局域网通信工具

类飞鸽传书（IP Messenger）的局域网即时通信工具，支持文字聊天和高速文件传输。

**当前架构**：程序只起一个后台服务（`lanserve`），界面用浏览器打开网页。
核心传输引擎是纯 C++、零依赖，文件传输走点对点并行多流，速度不受浏览器影响。

## 功能特性

- **跨平台**：Windows / macOS 均可运行（C++ 标准库 + OS socket API）
- **自动发现**：UDP 广播发现局域网内同伴，无需手动配置
- **文字聊天**：QQ 风格气泡界面，实时消息（SSE 推送）
- **高速文件传输**：并行多流 + 大缓冲，实测可达 126 MB/s（约 1 Gbps）
- **默认头像**：根据用户昵称自动生成确定性头像
- **本机命名**：自动获取计算机名 + 显示 IP 地址
- **零依赖**：`lanserve.exe` 静态编译，无需附带任何运行时 DLL

## 架构

思路：把「传输引擎」和「界面」彻底拆开。程序只起一个后台服务，界面交给浏览器网页。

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

**Windows**：两台电脑都复制 `网页版/` 目录，双击 `启动网页版.bat`。

**macOS**：编译后双击项目根目录的 `启动网页版.command`（脚本自动查找 `build/lanserve` + `web/`，并用 `--web` 指定网页路径）。

浏览器自动打开 `http://localhost:41233/`，左侧选择对方节点即可聊天 / 拖拽文件发送。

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

MSVC 编译无需附带任何运行时 DLL。中文路径 `局域网通信` 在 MSVC 下可正常处理（用 `src/core/MsvcCompat.h` 垫片解决 `ssize_t` 与 `min/max` 宏问题，不改核心逻辑）。

## 源码结构

```
src/core/          核心层（纯 C++，零依赖）
  - NetUtils       系统信息、IP 枚举
  - Discovery      UDP 发现协议（广播/应答/心跳/超时）
  - FileTransfer   并行多流文件传输（核心性能模块）
  - LNode          节点门面（发现+消息+文件 统一 API）
  - Protocol       二进制协议定义（大端序）
  - BinBuf         二进制读写工具
  - EventQueue     线程安全事件队列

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
│   ├── server/            网页版服务端（lanserve）
│   └── test/              测试代码（core_test）
├── web/                   网页版前端静态资源
├── 启动网页版.command      macOS 启动脚本（双击即启动服务并打开浏览器）
├── 网页版/                Windows 交付目录（lanserve.exe + web/ + 启动网页版.bat）
├── CMakeLists.txt         构建配置
└── README.md              本文档
```

## 构建（Windows / macOS）

只需 CMake 3.16+ 和 C++17 编译器（无需 Qt、无需 MinGW 运行时）。

### Windows（MSVC，推荐）

```bash
# 配置（Visual Studio 2022 + CMake）
cmake -S . -B web_build -G "Visual Studio 17 2022" -A x64
# 编译
cmake --build web_build --config Release --target lanserve
# 产物：web_build/Release/lanserve.exe（把 web/ 放到它旁边即可运行）
```

MSVC 编译无需附带任何运行时 DLL；中文路径 `局域网通信` 可正常处理（`src/core/MsvcCompat.h` 垫片解决 `ssize_t` 与 `min/max` 宏问题，不改核心逻辑）。

### macOS

```bash
# 安装依赖（仅需 cmake）
brew install cmake

# 配置与构建
cmake -S . -B build -DCMAKE_BUILD_TYPE=Release
cmake --build build -j$(sysctl -n hw.ncpu)
```

构建完成后，**双击项目根目录的 `启动网页版.command`** 即可启动服务并自动打开浏览器。
脚本会自动查找 `build/lanserve` 和 `web/` 目录，并用 `--web` 指定网页路径。

也可手动运行：`./build/lanserve --port 41233 --web ./web`

macOS 下 POSIX 分支自动生效（`getifaddrs`、`_NSGetExecutablePath` 等），中文路径无编码问题。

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