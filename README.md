<div align="center">

<img src="assets/cage-workbench.png" width="154" alt="Cage" />

# Cage

**在一个项目里使用多个 AI Agent，在电脑和手机之间继续工作。**

[下载安装包](https://github.com/HSGhost-stack/Claude-Cage/releases) · [插件市场](https://github.com/HSGhost-stack/cage-plugins) · [使用指南](docs/guide/index.md) · [反馈问题](https://github.com/HSGhost-stack/Claude-Cage/issues)

</div>

Cage 把终端、桌面程序、浏览器和编辑器放在同一个工作台里。你可以在项目里用 Claude Code 写代码，切到 Codex 检查改动，再从手机上查看进度、回答问题或处理审批。每段对话保留自己的来源和账号，换工具时不必重新选项目。

这里是 [HSGhost-stack 维护的分支](https://github.com/HSGhost-stack/Claude-Cage)，基于 [Lee-xeo/Claude-Cage](https://github.com/Lee-xeo/Claude-Cage) 开发。这个分支重点维护多 Agent 会话、可扩展的命令行工具和手机工作台。请从上方**本分支的发布页**获取配套的电脑端和 Android 安装包。

## 打开第一个项目

1. **启动环境。** Windows 用户安装 x64 版本，按引导完成虚拟化设置和环境初始化。首次使用可参考[安装指南](docs/guide/installation.md)和[网络配置](docs/guide/network.md)。
2. **打开项目文件夹。** 在电脑端把需要工作的目录加入项目。Agent 对共享目录的修改会写回原文件，建议先检查版本控制状态。
3. **选择工具。** Claude Code 随 Cage 提供。其他工具可从侧栏的「插件」进入「插件市场」安装。按所选工具的提示完成登录或模型配置。
4. **开始对话。** 点击项目旁的「＋」启动默认 CLI。想临时换工具、账号或桌面来源，点旁边的下拉箭头。普通终端也在这个菜单里。

## 从项目找到会话

从 0.2.14 开始，电脑侧栏按 Agent 和来源列出会话。展开一个项目就能区分终端和桌面版记录。点击历史记录会按原账号读取，具体能否续聊、停止任务或处理审批，取决于插件声明的能力。

| 我想做什么 | 在哪里操作 |
| --- | --- |
| 用 Pi 作为日常终端 | 从市场安装 Pi CLI，在「设置 → 会话管理」选为默认。第一次启动会下载插件指定的程序版本 |
| 每次新建都自己选 | 将默认 CLI 改为「每次选择」 |
| 临时停用一个 CLI | 关闭「会话管理 → 新会话」里的开关。电脑和手机都停止提供新建入口，已有终端和历史仍保留 |
| 只在本机隐藏记录 | 在「设置 → 会话管理」按 Agent 选择 CLI 或桌面版，展开可单独选择账号。已打开的终端会保留 |
| 置顶、改名或归档 | 悬停到会话行，或在手机上左滑。两端共享这些变更。在「设置 → 已归档会话」中搜索、筛选和恢复，插件的原始对话保留 |
| 换账号接着聊 | 在会话行选择「用其他账号继续」，确认目标账号和历史授权。仅支持指定记录接续的插件提供此选项 |
| 设置启动命令和登录方式 | 在「设置 → 通用」切换 Agent。可用选项由插件声明，启动命令用于新开终端 |
| 从指定账号继续桌面会话 | 点击该账号下的会话。需要原生窗口时打开对应账号的桌面程序，并在应用内选择会话 |
| 只在手机上隐藏某个来源 | 在手机「设置 → 项目列表显示的会话」里关闭它。该电脑配对的手机共用这一选择，电脑端不受影响 |

只有终端能力的插件也能使用。以 Pi 为例，可以新建终端、回到运行中的终端，或选择继续该目录的上一次对话。逐条显示历史需要额外的会话适配。

## 从 Android 继续工作

在电脑「设置 → 远程连接」中生成配对信息，用手机扫码或输入配对码。连接后，可以从同一个项目进入会话，也可以从侧栏打开远程浏览器和已安装的桌面程序。使用期间请保持电脑在线、环境运行。

手机工作台内置在 Cage 中，也可以独立更新。手机连接时，电脑会检查有没有兼容的新版工作台。更新在后台完成时，下次连接就能使用。下载或校验失败会沿用上次可用的界面。正在进行的对话不会被更新打断。

[手机配对指南](docs/guide/mobile.md) · [工作台更新和回退](docs/mobile-ui.md)

## 用插件接入新工具

先看你的工具能提供什么，再决定需要实现哪些接口。一个插件可以组合多种能力。

| 插件能力 | 声明方式 | 适用场景 |
| --- | --- | --- |
| 命令行工具 | `contributes.cliApps` | 启动环境中的现有命令，或按指定版本安装 npm 程序 |
| 桌面应用 | `contributes.desktopApps` | 安装并打开应用窗口 |
| 历史与续聊 | `contributes.conversations` | 按项目和账号读取会话，声明支持的继续方式 |
| 多账号 | `contributes.accounts` | 登录、额度、调度和账号切换，按工具能力提供 |
| 项目工具与页面 | `contributes.mcpServers`、`views`、`mobileViews` | 接入 MCP 工具，扩展电脑和手机上的交互 |

新增 CLI 的安装参数和启动方式、不同程序的历史格式与续聊逻辑都由插件描述或实现。使用已有接口时，发布插件即可。需要新增电脑接口或手机原生功能时，才需要更新对应程序。

[插件开发规范](docs/plugins.md) · [Pi 插件示例](https://github.com/HSGhost-stack/cage-plugins/tree/main/plugins/pi-cli) · [组合 Agent 插件](docs/agent-composition.md) · [会话动作](docs/conversation-actions.md) · [更新 PC 界面](docs/desktop-ui.md) · [更新手机界面](docs/mobile-ui.md#单独发布界面)

## 环境与权限

本地工作环境运行在轻量化的 Debian 虚拟机中，也可以连接自己的远程 Linux 环境。共享项目、主机工具和本机插件都有各自的访问范围。安装插件时请核对它的来源、运行位置和权限。授权在本机执行的操作会使用本机账户权限。

- [项目、终端与文件共享](docs/guide/workbench.md) · [账号与额度](docs/guide/accounts.md) · [插件与权限](docs/guide/plugins.md)
- [远程环境与 SSH](docs/guide/cloud.md) · [维护与备份](docs/guide/maintenance.md) · [故障排查](docs/guide/troubleshooting.md)

## 仓库与许可

本分支持续选取上游的修复和功能，保留上游 Go 模块路径、目录结构和环境数据布局。同步的提交会记录原始提交号，参见[2026-12-21 同步记录](docs/upstream-sync-2026-12-21.md)和[2026-12-20 同步记录](docs/upstream-sync-2026-12-20.md)。上游文档中的下载地址和某些界面描述可能与本分支不同。

感谢 [Lee-xeo/Claude-Cage](https://github.com/Lee-xeo/Claude-Cage) 和 [agent-vm](https://github.com/sylvinus/agent-vm) 的维护者。Cage 是独立社区项目。主项目使用 [MIT 许可](LICENSE)，随附组件保留各自许可。Mihomo 作为独立程序按 GPL-3.0 分发。详情见 [NOTICE](NOTICE)、[第三方许可](THIRD_PARTY_LICENSES) 和 [noVNC 许可](ui/vendor/novnc/LICENSE.txt)。

<details>
<summary>其他语言的 README（沿用上游版本）</summary>

[简体中文](README.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md) · [العربية](README.ar.md) · [فارسی](README.fa.md) · [한국어](README.ko.md) · [Español](README.es.md) · [မြန်မာဘာသာ](README.my.md) · [Беларуская](README.be.md) · [پښتو](README.ps.md) · [دری](README.prs.md) · [አማርኛ](README.am.md) · [Soomaali](README.so.md) · [ትግርኛ](README.ti.md) · [Français](README.fr.md)

</details>
