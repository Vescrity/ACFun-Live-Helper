# ACFun Live Helper

[![Release](https://img.shields.io/github/v/release/Vescrity/ACFun-Live-Helper?include_prereleases)](https://github.com/Vescrity/ACFun-Live-Helper/releases)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)
[![Wails](https://img.shields.io/badge/Wails-v2-red)](https://wails.io/)
[![Vue](https://img.shields.io/badge/Vue-3-42b883)](https://vuejs.org/)
[![Go](https://img.shields.io/badge/Go-1.21%2B-00ADD8)](https://go.dev/)

面向 AcFun 直播主播的现代化桌面端助手。基于 **Go + Vue 3 + Pinia** 构建，内嵌 `acfunlive-backend`，无需额外启动后端进程。

支持**双构建模式**：

| 模式 | 命令 | 构建依赖 | 运行时依赖 | 体积 |
|------|------|---------|-----------|------|
| **WebUI**（默认） | ① `npm run build` → ② `go build` | Node.js 18+（构建前端） | 无（纯 Go 静态链接，前端已嵌入） | ~20MB |
| **Wails 桌面版** | `go build -tags 'wails webkit2_41'` | Node.js 18+ + Wails CLI | 需 webkit2gtk-4.1 + GTK3 | ~20MB |

WebUI 模式下以本地 HTTP 服务运行，自动打开系统浏览器，**无需 WebView2 / WebKit**，可在任何有浏览器的平台上运行。

> **当前版本**：`v1.1.1` — [前往 Releases 下载](https://github.com/Vescrity/ACFun-Live-Helper/releases/latest)
>
> `v1.1.1` 提供 Linux amd64 与 arm64 预编译产物。后续标签发布将同时提供 WebUI 和 Wails 桌面版。

---

## 维护状态

本项目是从 [epstomai/ACFun-Live-Helper](https://github.com/epstomai/ACFun-Live-Helper) 分叉而来的独立分支，现已独立演进，**不再跟踪、同步或合并上游变更**。上游的提交历史与 issue 不代表本项目现状；问题反馈与贡献请提交至当前仓库。

## 目录

- [维护状态](#维护状态)
- [功能特性](#功能特性)
- [技术栈](#技术栈)
- [环境要求](#环境要求)
- [开发](#开发)
- [构建](#构建)
- [双模式对比](#双模式对比)
- [项目结构](#项目结构)
- [下载](#下载)
- [已知问题 / FAQ](#已知问题--faq)
- [开源协议](#开源协议)
- [致谢](#致谢)

## 功能特性

### 开播
- 一键开播 / 关播；标题、封面（支持 GIF）、主分类与子分类编辑
- 两种界面都可选择本地图片或导入公开的 HTTP(S) 图片链接。主实例校验并保存到当前配置（单张不超过 16 MiB、2400 万像素），再按界面的裁剪设置生成上传图；GIF 按原图上传。
- OBS 推流码自动同步 + 一键复制；推流码未变化不刷屏
- WebUI 和 Wails 均通过主实例控制 OBS。开启「接收流后自动开播」后，主实例负责等待转码；关闭 WebUI 标签页不会打断等待。停推、断开 OBS 或切换 AcFun 账号会取消尚未提交的开播。
- OBS 弹幕浏览器源 URL 可在连接后自动同步，手动同步后会立即刷新 OBS 浏览器源
- 转码 / 推流通道信息实时显示
- 直播录像剪辑权限开关（`SET_LIVE_CUT_STATUS`），支持打开剪辑页 / 复制原始链接
- 本场计时实时刷新，跨重启 / 切账号不丢失（按 UID 持久化）

### 直播间
- 弹幕 / 礼物 / 红包 / 关注 / 加入守护团 / 进场提示 实时流
- 同一场直播由主实例维护一条弹幕连接，主界面、弹幕窗和 OBS 共用。关闭 WebUI 标签页不会停止主实例监听。
- 在线观众列表（含粉丝牌等级、贡献排名）；房管管理（搜索 / 加管 / 取消管理 / 踢出 / 拉黑 / 解除拉黑）
- 弹幕互动：发送弹幕、颜文字快捷输入
- 弹幕语音朗读（TTS）：支持 Edge TTS 神经网络语音与 Windows SAPI 本地兜底，可按弹幕 / 礼物类型控制朗读
- 投喂榜（贡献排行）实时刷新

### 弹幕源 (OBS 浏览器源)
- 从助手复制当前配置的弹幕源地址。默认配置使用 `http://127.0.0.1:15370/overlay/default/danmaku-overlay.html`。重启同一配置可以继续使用该地址。已有浏览器源请同步一次新地址。
- 可填写 OBS 浏览器源名称，连接 OBS 后自动写入当前弹幕源 URL；手动同步会同时触发 OBS `refreshnocache` 刷新
- 助手运行期间，OBS 浏览器源连接后直接取得该配置已保存的样式。字号、颜色和缩放保存成功后实时生效，不需要先打开主界面；登录后还会接收当前直播间的弹幕。
- 用户名与弹幕内容可分别指定字体；可搜索字体选择器，键盘上下键实时预览，未确认自动回滚
- 气泡 / 文本颜色支持 HSV 选色器 + HEX / RGBA 输入 + Alpha 通道，弹层四象限自适应避免被边缘截断
- 一键预览动画效果（内置示例弹幕池）

### 数据
- 主实例按账号保存计时和直播历史，即使没打开 WebUI 标签页也能记录。结束时保存本场记录，再从 AcFun 补写观看、点赞、钻石、礼物和香蕉统计。
- 直播历史可查看在线人数和弹幕数的时间曲线。重新启动同一配置后可恢复计时，AcFun 总结暂不可用时会标记为待补。
- **录播下载**：两种界面都可保存 AcFun 提供的直接视频，以及未加密的 MPEG-TS 录播（`.m3u8` 分片会合并成 `.ts` 文件）。Wails 通过系统对话框选择保存位置，WebUI 准备好文件后交给浏览器下载。
- 录播在线回放（系统浏览器打开签名链接）；历史记录可单条删除
- 弹幕掉线不等于关播。主实例确认 AcFun 已关播或成功执行关播后，才进入直播收尾。

### 弹幕窗与主题
- 暗 / 亮主题切换，自适应配色
- 侧栏可折叠为图标，支持手动展开
- 弹幕窗直接接收主实例推送的当前直播间和弹幕，使用主实例的账号发送弹幕。WebUI 在新标签页打开，Wails 打开桌面置顶窗口并随主程序退出。
- Wails 桌面弹幕窗支持以下本机窗口操作：
  - **👻 鼠标穿透**：左键点击 👻 按钮进入穿透状态，鼠标事件落到下层窗口
  - **🎚️ 三态设置循环**：Header 置顶设置按钮可循环切换底部状态
  - **⌨️ 全局热键改键**：可自定义鼠标穿透退出热键（默认 `Ctrl+Alt+Shift+G`）

### 系统
- CPU / 内存 / 网络延迟实时监控
- macOS WebUI 使用内置字体列表，CPU 和内存读数暂显示为 `0`。
- 主窗口的“查看发布版本”按钮可打开 GitHub Releases，供用户查看版本和下载产物。
- 内置日志面板，支持打开日志文件夹快速排错
- 内嵌 `acfunlive-backend`，无需单独启动 / 配置后端

## 技术栈

- **Go 1.21+** — 主进程、HTTP / SSE / 系统监控 / 文件下载
- **Vue 3 + Pinia** — 前端 UI 与状态管理
- **Vite 8** — 前端构建
- **Lucide Vue** — 图标
- **Wails v2**（可选）— Go ↔ Webview2 桥接（仅 Wails 桌面版）
- **acfunlive-backend / acfundanmu** — A 站弹幕协议与开播 API

## 环境要求

### WebUI 模式（推荐 Linux）

| 需求 | 说明 |
|------|------|
| Go 1.21+ | 编译用 |
| Node.js 18+ | 构建前端用（仅构建时需要，运行二进制不需要） |
| 浏览器 | Chrome / Firefox / Edge 等现代浏览器 |

> 构建完成后得到的二进制是自包含的，不依赖 Node.js、`dist/` 或 `public/` 目录。

无需安装 WebView2、WebKit、GTK。

### Wails 桌面版

**Windows**
- Windows 10 / 11
- [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)（Win11 已内置）

**Linux**
- webkit2gtk-4.1
- GTK+ 3.0
- 安装参考（Arch Linux）：
  ```bash
  sudo pacman -S webkit2gtk-4.1 gtk3
  ```

### 开发工具链（通用）

- Go 1.21 或更高
- Node.js 18 或更高
- Wails v2 CLI（仅 Wails 模式需要）：`go install github.com/wailsapp/wails/v2/cmd/wails@latest`

## 开发

安装依赖：

```bash
npm install
go mod tidy
```

### WebUI 开发模式

浏览器打开 `http://localhost:5173`，Go 后端在 `http://localhost:15369`：

```bash
# 终端 1：前端热重载
npm run dev

# 终端 2：Go 后端
npm run dev:webui
```

### Wails 开发模式（Linux）

前端热重载 + Wails 自动重启 Go 后端：

```bash
npm run wails:dev
```

### 测试

```bash
npm run test:backend-client
```

## 构建

### WebUI 版（无 CGO 依赖，单文件分发）

```bash
# 第一步：构建前端（Vue → dist/）
npm install
npm run build

# 第二步：编译纯 Go 二进制（前端已嵌入，无需额外文件）
npm run build:webui

# 或直接
CGO_ENABLED=0 go build -o build/bin/aclivehelper-webui .
```

**产物**：`build/bin/aclivehelper-webui`（约 20MB，纯静态链接）

该二进制已完整内嵌前端页面、弹幕覆盖层 HTML 和静态资源，**无需 `dist/`、`public/` 或任何文件放在旁边**，单文件复制到任意目录即可运行：

```bash
# 复制到任意位置运行
cp build/bin/aclivehelper-webui /home/user/my-tools/
cd /home/user/my-tools/
./aclivehelper-webui

# 或自定义端口
./aclivehelper-webui --port 8080
```

自动打开浏览器访问 `http://127.0.0.1:15369`。

> **提示**：若需分发给其他用户，只需分发该二进制文件即可。
>
> 也可使用打包脚本一键完成（构建 + 编译 + 压缩打包）：
> ```bash
> ./scripts/build-webui.sh
> # 输出: build/bin/aclivehelper-webui + aclivehelper-*-webui-*.tar.gz
> ```

### Wails 桌面版（Windows / Linux）

```bash
npm run wails:build
```

指定 Linux/webkit2gtk-4.1：

```bash
npm run wails:build
# 背后执行：wails build -tags 'wails webkit2_41'
```

构建 Windows amd64：

```bash
npm run wails:build:win
```

Windows 一键构建脚本（含环境校验 + 依赖安装）：

```powershell
powershell -ExecutionPolicy Bypass -File .\build-windows.ps1
```

Wails 构建产物默认位于 `build/bin/ACFun Live Helper.exe`。

## 双模式对比

| 特性 | WebUI 模式 | Wails 桌面版 |
|------|-----------|-------------|
| CGO | ❌ 无 | ✅ 有 |
| 构建依赖 | Node.js 18+ | Node.js 18+ + Wails CLI |
| 运行时依赖 | 仅浏览器 | webkit2gtk / WebView2 |
| 二进制体积 | ~20MB | ~20MB |
| 分发方式 | **单文件**，复制即用 | 需动态库支持 |
| 链接方式 | 静态链接 | 动态链接 |
| 悬浮置顶弹幕窗 | ❌ 新浏览器标签页 | ✅ 原生窗口 |
| 鼠标穿透 / 全局热键 | ❌ | ✅（仅 Windows） |
| 窗口置顶 | 浏览器手动管理 | ✅ 原生支持 |
| 系统文件对话框 | 浏览器 `<input type=file>` / `<a download>` | ✅ 原生对话框 |
| 剪贴板 | `navigator.clipboard` | ✅ wails runtime |

> WebUI 模式适合 Linux 用户（避免 webkit2gtk 依赖）和需要轻量运行的用户。Wails 模式保留完整的桌面体验。

## 项目结构

```text
.
├── .github/
│   └── workflows/
│       └── release.yml  # CI：多平台构建 + Release 发布
├── backend/              # Go 后端命令与业务封装
├── public/               # 静态资源（弹幕覆盖层等）
├── scripts/              # 构建与打包脚本
│   └── build-webui.sh    # WebUI 一键构建 + 打包
├── src/                  # Vue 前端源码
│   ├── services/         # 前端服务封装（nativeBridge.js 适配双模式）
│   ├── stores/           # Pinia 状态管理
│   └── utils/            # 通用工具
├── third_party/          # 第三方 Go 依赖源码
├── wailsjs/              # Wails 生成的前后端桥接代码（仅 Wails 模式）
├── app.go                # 共享业务逻辑
├── bridge_wails.go       # Wails 特有实现                    [build tag: wails]
├── bridge_webui.go       # WebUI HTTP API 实现               [build tag: !wails]
├── assets.go             # 两种界面共用的嵌入式前端和弹幕源资源
├── main.go               # Wails 入口                        [build tag: wails]
├── main_webui.go         # WebUI 入口                        [build tag: !wails]
├── platform_*.go         # 平台窗口配置                       [build tag: *_&&wails]
├── main_*_*.go           # 跨平台 watchParentProcess          [build tag: *_&&wails]
├── mouse_clickthrough_*.go # 鼠标穿透/全局热键                  [build tag: *_&&wails]
├── sysstats_*.go         # 系统统计/字体获取（共享）
├── package.json          # 前端脚本与依赖
└── wails.json            # Wails 项目配置
```

## 1.1.0 更新重点

- 新增弹幕 TTS：可朗读普通弹幕与礼物/香蕉，支持语速、音量、队列长度、朗读长度和发音人选择。
- 新增 OBS 浏览器源 URL 同步：填写源名称后，连接 OBS 可自动写入弹幕源 URL；手动同步会立即刷新浏览器源。
- 优化弹幕源与 TTS 文本处理：颜文字、emoji、隐藏标签和中日文语种会更适合朗读。

## 下载

预编译版本由 [GitHub Actions](.github/workflows/release.yml) 自动构建并发布到本仓库 Releases 页面：

- 最新版本：<https://github.com/Vescrity/ACFun-Live-Helper/releases/latest>
- 全部版本：<https://github.com/Vescrity/ACFun-Live-Helper/releases>

`v1.1.1` 的附件包含 Linux amd64 与 arm64。后续标签发布将提供以下产物：

| 界面 | 平台 | 架构 |
|------|------|------|
| WebUI | Linux、Windows、macOS | amd64、arm64 |
| Wails 桌面版 | Linux、Windows | amd64 |

Windows 使用 ZIP，Linux 和 macOS 使用 TAR.GZ，每个压缩包附带 `.sha256` 校验文件。

默认配置保存在系统配置目录下的 `ACFun Live Helper/profiles/profile-default`。启动时传入 `--profile <名称>` 可选择其他配置。退出当前实例后即可切换配置。WebUI 与 Wails 使用同一配置时，只能启动一个主实例。

## 已知问题 / FAQ

- **登录失败 / 滑块验证**：A 站风控会偶发要求滑块验证，本助手暂未集成滑块求解，请到网页版手动通过一次后再尝试。
- **录播下载文件后缀是 `.ts`**：A 站录播以 HLS 切片下发，拼接结果就是 MPEG-TS 流。VLC 可直接播放；如需 mp4：

  ```bash
  ffmpeg -i "xxx.ts" -c copy "xxx.mp4"
  ```

- **OBS 浏览器源不刷新**：先确认 URL 端口是 `:15370`。如果改的是源 URL，请在 OBS 联动里填写准确的浏览器源名称后点“同步弹幕源”，助手会写入 URL 并触发 OBS 刷新；样式变化则通过 SSE 实时推送。
- **TTS 没声音**：Edge TTS 需要联网；网络不可用时会尝试 Windows SAPI。请确认系统音量、发音人选择和朗读开关状态。
- **Linux 上无法启动 Wails 版**：确认已安装 webkit2gtk-4.1（系统没有 4.0 版本），使用 `npm run wails:build` 自动携带 `webkit2_41` tag。推荐直接使用 **WebUI 模式**（单二进制分发，无需任何系统库）：按照[构建说明](#webui-版无-cgo-依赖单文件分发)编译即可。
- **本场总结里时长 00:00:00**：通常是关播时 `GET_SUMMARY` 返回失败，助手会用本场计时器估算 duration 兜底，下次进入数据页会再尝试拉取真实总结。

## 开源协议

本项目采用 **[GNU GPL v3](LICENSE)** 开源协议进行授权分发。

依据 GPL v3 协议规范，任何基于本项目的分发、修改与二次开发行为，均需**保持开源**并沿用 GPL v3 协议。

## 致谢

- 本项目最初 fork 自 [epstomai/ACFun-Live-Helper](https://github.com/epstomai/ACFun-Live-Helper)（作者 **@epstomai**），现已独立维护，不再与上游同步。
- **[acfundanmu](https://github.com/orzogc/acfundanmu)** by **@orzogc** — A 站弹幕协议与开播 API 的核心实现，本助手的 `third_party/acfundanmu` 完整内嵌该项目源码。
- **[acfunlive-backend](https://github.com/orzogc/acfunlive-backend)** by **@orzogc** — 直播会话管理 / WebSocket / 命令分发后端，本助手的 `backend/` 在其基础上裁剪集成。
- **[Wails](https://wails.io/)** — Go + Webview2 桌面应用方案。
- **[Lucide](https://lucide.dev/)** — 简洁现代的图标集。

非常感谢上述项目让 ACFun Live Helper 成为可能。
