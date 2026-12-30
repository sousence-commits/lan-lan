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
- **端口自动避让**：起始端口被占用时，自动向上寻找空闲端口组并打开对应网页
- **零依赖**：`lanserve.exe` 静态编译，无需附带任何运行时 DLL

## 架构

思路：把「传输引擎」和「界面」彻底拆开。程序只起一个后台服务，界面交给浏览器网页。

```
浏览器（界面）  ←HTTP/SSE→  本机 lanserve 服务  ←点对点TCP并行多流→  其它电脑的服务
```

- 界面：QQ 风格网页，打开 `http://localhost:41233/`（端口被占用时自动顺延）
- 实时推送：SSE（Server-Sent Events），peer 变化 / 聊天 / 文件请求 / 进度 / 完成 即时刷新
- 文件发送：浏览器把文件原始字节 POST 给本机服务 → 服务暂存后调核心 `sendFile` 并行多流发出
- 文件接收：对方发 offer → 网页弹出确认框 → 点「接收」才真正接收（安全）

### 目录结构

```
lan-lan/
├── CMakeLists.txt          构建配置（按平台自动决定 app 目录并组装交付物）
├── build.command           macOS 一键构建（build_mac/ + app_mac/）
├── build.bat               Windows 一键构建（build_window/ + app_window/）
├── src/                    源代码
│   ├── core/               核心层（网络、文件传输）
│   ├── server/             网页版服务端（lanserve）
│   └── test/               测试代码（core_test）
├── web/                    网页版前端静态资源（源）
├── scripts/                启动脚本模板（构建时复制到对应 app 目录）
│   ├── 启动网页版.command
│   └── 启动网页版.bat
├── build_mac/              macOS 构建中间产物
├── build_window/           Windows 构建中间产物
├── app_mac/                macOS 交付目录（lanserve + web/ + 启动网页版.command）
└── app_window/             Windows 交付目录（lanserve.exe + web/ + 启动网页版.bat）
```

### 使用

**macOS**：双击根目录 `build.command` 构建，然后双击 `app_mac/启动网页版.command` 启动。

**Windows**：双击根目录 `build.bat` 构建，然后双击 `app_window/启动网页版.bat` 启动。也可直接把整个 `app_window/` 目录复制到另一台电脑运行。

浏览器会自动打开实际使用的地址（默认 `http://localhost:41233/`），左侧选择对方节点即可聊天 / 拖拽文件发送。

两台电脑会自动通过 UDP 广播互相发现，无需配置 IP。若同机开两个实例测试发现功能，会因「本机 IP 相同被忽略」而看不到对方（这是核心层设计，属正常）。

### 端口自动避让

`--port` 指定的是**起始端口**（默认 41233）。如果该端口或对应的核心端口已被占用，服务会自动向上顺延，整组端口保持相对关系：

| 实例 | UDP 发现 | TCP 服务 | HTTP 网页 |
|------|----------|----------|-----------|
| 第 1 个 | 41231 | 41232 | 41233 |
| 第 2 个 | 41233 | 41234 | 41235 |

启动脚本会读取服务输出的实际端口并打开对应网页，无需手动改端口或关闭旧实例。

### 命令行参数

| 参数 | 说明 | 默认 |
|------|------|------|
| `--port` | 网页 HTTP 起始端口（被占用时自动顺延） | 41233 |
| `--web`  | 网页静态资源目录（exe 同级 `web/` 可省略） | `<exe目录>/web` |
| `--name` | 显示名（默认取计算机名） | 自动 |
| `--recv` | 接收文件保存目录 | 默认下载目录 |

## 构建（Windows / macOS）

只需 CMake 3.16+ 和 C++17 编译器（无需 Qt、无需 MinGW 运行时）。

### 一键构建（推荐）

- **macOS**：双击 `build.command` → 使用 `build_mac/` 作为构建目录，产物自动组装到 `app_mac/`
- **Windows**：双击 `build.bat` → 使用 `build_window/` 作为构建目录，产物自动组装到 `app_window/`

CMake 在编译 `lanserve` 后会自动把 `web/` 静态资源与对应平台的启动脚本复制到 `app_<平台>/`，并给 `.command` 加上可执行权限。

### 手动构建

```bash
# macOS
cmake -S . -B build_mac -DCMAKE_BUILD_TYPE=Release
cmake --build build_mac -j$(sysctl -n hw.ncpu)

# Windows（Visual Studio 2022 + CMake）
cmake -S . -B build_window -G "Visual Studio 17 2022" -A x64
cmake --build build_window --config Release --target lanserve
```

MSVC 编译无需附带任何运行时 DLL；中文路径可正常处理（`src/core/MsvcCompat.h` 垫片解决 `ssize_t` 与 `min/max` 宏问题，不改核心逻辑）。
macOS 下 POSIX 分支自动生效（`getifaddrs`、`_NSGetExecutablePath` 等），中文路径无编码问题。

## 性能测试

核心测试 `core_test` 验证端到端功能（可执行文件在 `build_<平台>/core_test`）：

```bash
./build_mac/core_test
```

测试内容：
- 文本消息收发
- 200MB 文件并行传输（4 流）
- 逐字节内容比对

实测结果：200MB 文件约 1.6 秒完成，吞吐 126 MB/s（约 1 Gbps），接近万兆网卡极限。

## 默认配置

| 参数 | 值 | 说明 |
|------|-----|------|
| discPort | 41231 | UDP 发现端口（起始值，占用时顺延） |
| servicePort | 41232 | TCP 服务端口（起始值，占用时顺延） |
| httpPort | 41233 | 网页 HTTP 端口（起始值，占用时顺延） |
| parallelStreams | 4 | 文件传输并行流数 |
| chunkSize | 1 MB | 每块传输大小 |
| socketBuffer | 4 MB | Socket 缓冲区 |
| heartbeatSec | 5 | 心跳间隔（秒） |
| peerTimeoutSec | 20 | 节点超时（秒） |

可在 `src/core/Config.h` 中修改核心默认参数。

## 协议设计

- **发现端口**：UDP 41231（广播 ANNOUNCE / 应答 ANSWER / 心跳 / 超时）
- **服务端口**：TCP 41232（消息通道 + 文件流通道）
- **文件传输**：发送端将文件切分为 N 段（默认 4 段），每段一条 TCP 连接并行传输
- **所有整数**：大端序（网络字节序）
- **字符串格式**：`[u16 长度][UTF-8 内容]`
