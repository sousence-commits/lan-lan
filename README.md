# LanChat - 局域网通信工具

类飞鸽传书（IP Messenger）的局域网即时通信工具，支持文字聊天和高速文件传输。

**当前架构**：核心引擎已用 **Go** 重写（`lanserve`），程序只起一个后台服务，界面用浏览器打开网页。
文件传输走点对点并行多流 TCP，速度不受浏览器影响。协议与旧 C++ 版**字节级兼容**，新旧版本可互通。

## 功能特性

- **跨平台**：Windows / macOS 均可运行（唯一第三方依赖为纯 Go 的 SQLite 驱动，无需 CGO / C 编译器）
- **自动发现**：UDP 广播发现局域网内同伴，无需手动配置
- **朋友列表**：自动发现并展示局域网内其它电脑（不再叫「在线节点」）
- **文字聊天**：QQ 风格气泡界面，实时消息（SSE 推送）
- **图片消息**：拖拽或选择图片（≤10MB）即像 QQ 一样内联收发，双方实时显示、自动存入历史；超限图片自动转为普通文件发送
- **聊天记录本地保存**：收发记录自动落盘 **SQLite**（`data/chat.db`，含图片 BLOB），重启后选择朋友即可看到历史
- **多行输入框**：支持回车发送、Shift+回车换行，框体更高、可显示多行内容
- **高速文件传输**：并行多流 + 大缓冲
- **接收自选保存位置**：收到文件时可在弹窗中选择保存到哪个目录
- **气泡内进度**：文件传输进度直接显示在对应消息气泡内
- **状态区分**：文件传输区分 发送中 / 成功 / 失败 三种状态，失败附原因
- **端口自动避让**：起始端口被占用时，自动向上寻找空闲端口组并打开对应网页
- **零依赖**：Go 静态编译，无需附带任何运行时 DLL

## 架构

思路：把「传输引擎」和「界面」彻底拆开。程序只起一个后台服务，界面交给浏览器网页。

```
浏览器（界面）  ←HTTP/SSE→  本机 lanserve 服务  ←点对点TCP并行多流→  其它电脑的服务
```

- 界面：QQ 风格网页，打开 `http://localhost:41233/`（端口被占用时自动顺延）
- 实时推送：SSE（Server-Sent Events），peer 变化 / 聊天 / 文件请求 / 进度 / 完成 即时刷新
- 文件发送：浏览器把文件原始字节 POST 给本机服务 → 服务暂存后并行多流发出
- 文件接收：对方发 offer → 网页弹出确认框（可选保存目录）→ 点「接收」才真正接收（安全）
- 聊天记录：服务端写入 SQLite（WAL 模式），前端选择朋友时一次性加载历史
- 图片发送：浏览器把图片字节 POST 给本机服务 → 走消息通道单帧发出（≤10MB），双方内联显示；图片以 BLOB 存库，历史回显走 `/api/image/<id>`

### 目录结构

```
lan-lan/
├── go/                     Go 源码（模块 lanchat）
│   ├── cmd/lanserve/       服务入口（HTTP/SSE + 静态页面 + CLI）
│   ├── internal/lan/       核心层（发现 / 传输 / 节点 / 存储 / 协议）
│   ├── main.go 等          Wails v3 骨架（保留，供未来原生桌面版）
│   └── go.mod
├── web/                    网页版前端静态资源（源）
├── scripts/                启动脚本模板（构建时复制到对应 app 目录）
│   ├── 启动网页版.command
│   └── 启动网页版.bat
├── app_mac/                macOS 交付目录（lanserve-amd64 / lanserve-arm64 + web/ + 启动网页版.command）
├── app_window/             Windows 交付目录（lanserve.exe + web/ + 启动网页版.bat）
├── build.command           macOS 一键构建（Go，产出双架构二进制）
├── build.bat               Windows 一键构建（Go）
├── src/                    旧 C++ 实现（保留参考；协议与其字节级兼容）
└── CMakeLists.txt          旧 C++ 构建配置（保留参考）
```

### 使用

**macOS**：双击根目录 `build.command` 构建，然后双击 `app_mac/启动网页版.command` 启动。
启动脚本会自动按本机架构（Apple 芯片 / Intel）选择对应二进制。

**Windows**：双击根目录 `build.bat` 构建，然后双击 `app_window/启动网页版.bat` 启动。也可直接把整个 `app_window/` 目录复制到另一台电脑运行。

浏览器会自动打开实际使用的地址（默认 `http://localhost:41233/`），左侧**朋友列表**选择对方即可聊天 / 发图片 / 拖拽文件发送。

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
| `--recv` | 接收文件默认保存目录 | 系统下载目录 |

> 网页端接收文件时可在确认弹窗里**临时选择**保存目录，优先级高于 `--recv`。

### 数据保存

- 聊天记录：**SQLite** `<交付目录>/data/chat.db`（WAL 模式；含收发方向 / 对端 / 内容 / 文件结果 / 图片 BLOB）
  - 旧版 `chat.jsonl` 已弃用；图片消息以 BLOB 存库，历史回显通过 `/api/image/<记录id>` 按需加载
- 接收文件：默认系统下载目录，可在接收弹窗中选择其它目录

## 构建（Windows / macOS）

只需 Go 1.21+。唯一第三方依赖是 `modernc.org/sqlite`（纯 Go 实现的 SQLite，无需 CGO / C 编译器，
首次编译稍慢，之后有构建缓存）。`go mod download` 走国内代理 `https://goproxy.cn` 即可。

### 一键构建（推荐）

- **macOS**：双击 `build.command` → 交叉编译 amd64 / arm64 双架构，产物组装到 `app_mac/`
- **Windows**：双击 `build.bat` → 编译 `app_window/lanserve.exe` 并同步 `web/`

### 手动构建

```bash
cd go

# Windows
go build -ldflags "-s -w" -o ../app_window/lanserve.exe ./cmd/lanserve

# macOS（本机架构）
go build -ldflags "-s -w" -o ../app_mac/lanserve ./cmd/lanserve

# macOS 双架构（交付用）
GOOS=darwin GOARCH=amd64 go build -ldflags "-s -w" -o ../app_mac/lanserve-amd64 ./cmd/lanserve
GOOS=darwin GOARCH=arm64 go build -ldflags "-s -w" -o ../app_mac/lanserve-arm64 ./cmd/lanserve
```

构建后把 `web/` 复制到 exe 同级的 `web/` 目录即可。

### 测试

```bash
cd go
go test ./internal/lan/
```

集成测试覆盖：文本消息收发、3MB 文件 4 流并行传输（逐字节比对）、接收拒绝路径、
1MB 图片消息收发（逐字节比对 + MIME 校验）、SQLite 存储往返（插入 / 历史 / 图片 BLOB / limit 截尾）。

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

可在 `go/internal/lan/config.go` 中修改核心默认参数。

## 协议设计

- **发现端口**：UDP 41231（广播 ANNOUNCE / 应答 ANSWER / 心跳 / 超时）
- **服务端口**：TCP 41232（消息通道 + 文件流通道，首字节区分通道）
- **文件传输**：发送端将文件切分为 N 段（默认 4 段），每段一条 TCP 连接并行传输
- **图片消息**：类型号 8（Go 版扩展），走消息通道单帧 `[u16 type|u16 nameLen|name|u16 fileNameLen|fileName|u32 imgLen|imgBytes]`，上限 10MB；旧 C++ 版无此类型，收到时会忽略（不会崩溃）
- **所有整数**：大端序（网络字节序）
- **字符串格式**：`[u16 长度][UTF-8 内容]`
- **兼容性**：与旧 C++ 版（`src/`）协议字节级一致，新旧版本可混布互通