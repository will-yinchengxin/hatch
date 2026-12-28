<div align="center">

<img src="build/appicon.png" alt="Hatch" width="120" />

# Hatch

**macOS 脚本管理与开发环境仪表盘**

![Platform](https://img.shields.io/badge/platform-macOS%20arm64-000000?logo=apple&logoColor=white)
![Go](https://img.shields.io/badge/Go-1.23+-00ADD8?logo=go&logoColor=white)
![Wails](https://img.shields.io/badge/Wails-v2.12-DF0000?logo=wails&logoColor=white)
![Alpine.js](https://img.shields.io/badge/Alpine.js-v3-8BC0D0?logo=alpinedotjs&logoColor=white)
![Pico CSS](https://img.shields.io/badge/Pico%20CSS-v2-13795B)
![Vite](https://img.shields.io/badge/Vite-v8-646CFF?logo=vite&logoColor=white)
[![License: MITNC-1.0](https://img.shields.io/badge/License-MITNC--1.0-red.svg)](LICENSE)

</div>

Hatch 是一款面向 Apple Silicon Mac 的桌面工具。在任意页面按 `⌘K`，就能查找并运行脚本或预设、跳转页面和执行常用操作。你也可以在同一个窗口管理 AI 编码助手、维护 Clash Verge Rev、查看主机状态和记录待办。

[快速开始](#快速开始) · [功能模块](#功能模块) · [模块开关](#模块开关) · [开发](#开发) · [打包发布](#打包发布)

![工作台按目录和收藏分组展示脚本，右侧可选择参数预设并查看运行日志](docs/screenshots/workbench.png)

## 界面一览

以下截图来自当前生产构建，脚本、用量、主机指标、网络信息和备忘录均为虚构演示数据。五个模块各有一枚蛋壳图标，概览使用大图，AI 和 VPN 子页使用紧凑页头。点击表格中的图片可查看大图。

| AI 概览 | 编码助手 |
|---|---|
| [![模型连接、助手用量和工具统计](docs/screenshots/ai-overview.png)](docs/screenshots/ai-overview.png) | [![Claude Code、Codex 和 Antigravity 三栏用量与配置](docs/screenshots/ai-agents.png)](docs/screenshots/ai-agents.png) |
| **Skills 同步** | **MCP 配置** |
| [![按客户端筛选和同步 Skills](docs/screenshots/ai-skills.png)](docs/screenshots/ai-skills.png) | [![按服务查看各客户端的 MCP 配置与启用状态](docs/screenshots/ai-mcp.png)](docs/screenshots/ai-mcp.png) |
| **VPN 体检概览** | **VPN 策略组与节点** |
| [![连接状态、公网出口、当前节点与订阅流量](docs/screenshots/vpn-overview.png)](docs/screenshots/vpn-overview.png) | [![节点延迟、整组测速与切换](docs/screenshots/vpn-nodes.png)](docs/screenshots/vpn-nodes.png) |
| **VPN 自定义规则** | **主机监控** |
| [![分流规则、规则测试和配置预览](docs/screenshots/vpn-rules.png)](docs/screenshots/vpn-rules.png) | [![主机资源趋势和进程列表](docs/screenshots/host.png)](docs/screenshots/host.png) |
| **备忘录** | **设置与模块图鉴** |
| [![单词本、词义和复习入口](docs/screenshots/memo.png)](docs/screenshots/memo.png) | [![关于 Hatch 与五枚模块蛋壳图鉴](docs/screenshots/about-gallery.png)](docs/screenshots/about-gallery.png) |

## 功能模块

五个模块可以[单独显示或隐藏](#模块开关)。只用工作台时，无需配置 AI 服务或安装 VPN 客户端。

### 工作台

- 自动扫描脚本目录，识别 `@hatch.*` 注解。扫描不会执行脚本。可按名称或修改时间排序，筛选收藏、服务和定时任务，单独刷新列表时保留编辑草稿。
- 运行一次性脚本、启动或停止常驻服务，查看实时日志和失败记录。支持参数预设、前置脚本、定时任务、单脚本环境变量和完成通知。
- 导入 `.env` 内容，管理 `~/.zshrc` 中的 Hatch 区块，检查 PATH 和依赖。内置编辑器可对比 AI 建议与原文，采用后仍需保存才会写入文件。

### AI

| 功能 | 支持范围 |
|---|---|
| 编码助手 | 查看 Claude Code、Codex、Antigravity 的安装状态和可用额度，管理模型与预设。用量及重置时间取决于各客户端提供的数据 |
| Skills | 从三个客户端导入到主仓库，处理同名冲突，按客户端单独或批量同步 |
| MCP | 直接读取三个客户端的配置，新增或编辑前预览变更，支持连接测试。只读来源不可编辑 |
| Hooks | 在 Claude Code 与 Codex 之间同步命令型 Hook，可用事件因客户端而异 |
| 连接与提示词 | 管理兼容 OpenAI 接口的模型服务、调用日志和提示词模板，根据需求生成提示词草稿 |
| 模型榜单 | 基于 Arena 和 Epoch AI 的公开数据，按领域查看 Top 4 推荐和完整排名 |
| 文档快链 | 搜索并打开本地文档。日志和 Skills 的存储位置、保留策略与备份在「⚙ 设置 → 数据与备份」管理 |

### VPN、主机与备忘录

- **VPN** 依赖 Clash Verge Rev。查看出口地址、订阅流量和实时连接，按策略组测速并切换节点。支持编辑分流、Hosts、Fake-IP、DNS 和 TUN 绕过规则。内核在线时可热加载，离线时保存的规则在下次启动后生效。支持配置校验、备份预览与恢复。
- **主机** 展示 CPU、内存、磁盘和网络趋势，以及设备支持的温度和风扇读数。可查询进程与监听端口、测速、预览存储清理结果、设置防休眠和异常提醒。
- **备忘录** 支持输入「明天 9:30 交周报 #工作 !高」创建待办，附加图片和文件。单词本支持查词、发音、AI 补全和间隔复习。**待办提醒仅在 Hatch 运行时触发。**

### 数据与隐私

配置、脚本缓存和备忘录默认保存在 `~/Library/Application Support/Hatch/`。AI 请求会将相关输入发给选定的模型服务，榜单刷新、在线查词和网络检测等功能也会访问网络。

> `config.json` 中的 AI API Key 以明文保存。客户端配置、调用日志和备份也可能包含敏感信息，请勿直接公开。

## 快速开始

### 下载 DMG 并首次打开

1. 在发布页的 **Assets** 中下载 `Hatch-<版本>-arm64.dmg`。安装预编译版本只需要一台 Apple Silicon Mac。[Hatch Releases](https://github.com/will-yinchengxin/hatch/releases)
2. 双击下载的 DMG，把 **Hatch.app** 拖入「应用程序」，然后从 Finder 的「应用程序」打开 Hatch。
3. 若 macOS 提示无法验证开发者，确认安装包来自上述发布页，再打开「系统设置 → 隐私与安全性」。向下找到 Hatch 的提示，点击「仍要打开」，在弹窗中确认。[Apple 官方打开指引](https://support.apple.com/zh-cn/102445)

首次使用时可以在引导或工作台点击「✨ 创建示例脚本」，选好参数后点「运行」查看输出。已有脚本时，打开「工作台 → 目录」，用「选择文件夹…」添加脚本目录。

### 从源码编译

- Apple Silicon Mac（`darwin/arm64`）
- Go 1.23+ 和 Xcode Command Line Tools（原生构建使用 CGO）
- Node.js 20.x（至少 20.19）或 22.12 及以上，以及 npm（前端构建）
- Wails CLI v2：`go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0`
- 可选：`create-dmg`（`brew install create-dmg`，仅打 DMG 时需要）

在仓库根目录执行以下命令，无需 Apple 开发者账号。

```bash
make build      # 构建 build/bin/Hatch.app
make open       # 直接运行构建产物
```

#### 安装源码构建的应用

先退出正在运行的 Hatch，再执行 `make install`。该命令会**删除已有的 `/Applications/Hatch.app` 并复制新包**，无需手动删除旧版。需要回退时，请先另存旧应用。安装操作不会删除用户数据目录。

## 模块开关

点击顶栏「⚙ 设置」，打开「模块显示」，即可显示或隐藏工作台、AI、VPN、备忘录或主机。更改即时生效，界面会保留至少一个模块。定时任务、备忘提醒和自动清理照常运行。

「设置 → 快捷键与关于」中的模块蛋壳图鉴始终展示五枚蛋壳，点击可见模块的卡片即可打开对应页面。

也可以编辑 `~/Library/Application Support/Hatch/config.json` 中的 `modules`。

```json
{
  "modules": {
    "workbench": true,
    "ai": true,
    "vpn": false,
    "memo": true,
    "host": true
  }
}
```

| 键 | 模块 | 顶栏蛋壳 |
|---|---|---|
| `workbench` | 工作台 | 鸡蛋 |
| `ai` | AI（同时隐藏右上角「✦ AI」快捷面板） | 恐龙蛋 |
| `vpn` | VPN（同时隐藏右上角 VPN 状态按钮） | 海龟蛋 |
| `host` | 主机 | 鸸鹋蛋 |
| `memo` | 备忘录 | 鹌鹑蛋 |

- 未写 `modules` 或缺少某个键时，该模块默认**显示**。
- 修改后**无需重启**：点击顶部「↻ 刷新」或切回 Hatch 窗口即生效；当前模块被隐藏时自动切到其他可见模块。
- 全部关闭时会保留工作台，窗口不会为空。
- 其他设置的保存会保留磁盘上的 `modules`。在「模块显示」修改开关会保存新的显示设置。

---

## 开发

```bash
make dev          # cd src && wails dev，热更新开发模式（自动打开窗口）
make test         # 后端 go test -race ./...，前端 npm test
make test-short   # 仅运行后端常规测试
```

- 开发服务器地址以终端输出为准，可在浏览器开发者工具中通过 `window.go.app.App.<Method>()` 调用 Go 方法。
- 新克隆的仓库需要先构建一次前端（`make build` 或 `cd frontend && npm ci && npm run build`），生成 `src/web/dist` 后 `go test` / `go vet` 才能编译通过（该目录会被嵌入二进制）。
- `frontend/wailsjs/**` 由 Wails 在 `wails dev` / `wails build` 时自动生成，请勿手动编辑。

### 架构约定

- **前后端分离**：`frontend/` 是独立的 Vite 工程；`src/` 是 Go module（`module hatch`）与 Wails 工程目录。所有 Go / Wails 命令都在 `src/` 下执行（Makefile 已内置 `cd src`）。
- **后端分层**：`src/app` 是唯一绑定到前端的包（JS 中为 `window.go.app.App`），按界面模块拆分文件，只负责加锁、保存配置、发送事件；具体逻辑放在对应的模块包（`core` / `workbench` / `ai` / `vpn` / `memo` / `hostmonitor`）。模块包不依赖 Wails 和 `app`，`core` 不依赖任何业务模块。
- **前端约定**：Alpine.js v3 + Pico CSS v2，不使用 Tailwind；`main.js` 先 import Pico 再 import `./style.css`；新功能不写内联 `style`，在 `frontend/src/styles/` 的对应文件定义具名 class。

---

## 打包发布

目标平台固定为 **Apple Silicon macOS（`darwin/arm64`）**，由根目录 `Makefile` 驱动：

| 命令 | 作用 |
|---|---|
| `make build` | `cd src && wails build -platform darwin/arm64`，增量编译 → `build/bin/Hatch.app` |
| `make build-clean` | 加 `-clean` 完整重新编译 |
| `make sign` | 对 `Hatch.app` 做 **ad-hoc 自签名**（`codesign --sign -`，无需开发者证书） |
| `make dmg` | 用 `create-dmg` 打成 `build/bin/Hatch-<version>-arm64.dmg`（依赖 `sign`） |
| `make release` | 完整发布链：`build-clean → sign → dmg` |
| `make install` | 替换 `/Applications/Hatch.app` 并 `xattr -cr` 清除隔离属性 |
| `make open` | `xattr -cr` 后直接运行，绕过 Gatekeeper |

也可以使用 `./scripts/release.sh <version>` 一次完成构建、签名和 DMG 打包。

### 发布要点

- **签名策略** 使用 ad-hoc 自签名。请只运行来源可信的构建产物，`make install` 和 `make open` 会清除应用包的扩展属性。
- **分发物**：单个 `.dmg`，拖入 `/Applications` 即可。
- **版本号**：`Makefile` 的 `VERSION` 与 `src/wails.json` 的 `productVersion` 需要保持一致：

  ```bash
  make release VERSION=2.2.2   # 仅设置打包版本，需事先手动更新 productVersion
  ```

---

## 🤝 参与贡献

欢迎提交 Issue 和 Pull Request。

- 后端逻辑放在对应的模块包（`core` / `workbench` / `ai` / `vpn` / `memo` / `hostmonitor`），`src/app` 只做 Wails 绑定；模块包不依赖 Wails 和 `app`。
- 前端使用 Alpine.js + Pico CSS，不引入 Tailwind，新样式写进 `frontend/src/styles/` 的对应文件，避免内联 `style`。
- 提交前请运行 `make test`，涉及界面的改动请附一张截图。
- AI 修改建议需由用户确认，不要静默写入配置、脚本或 zshrc。

## 📝 License

[MIT + NO CLAUDE License (MITNC-1.0)](LICENSE)（`LicenseRef-MITNC-1.0`）。
