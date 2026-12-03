# 示例：Antigravity 账号适配器（只有说明和清单）

这是第 7 条"通用多账号框架"的示例插件，用来说明一个应用插件怎样接入多账号功能。**这里只有清单，没有服务程序**：不要直接安装这个目录。它不替换用户现有的 `antigravity-accounts` 插件，也不读那个插件的任何数据。

## 分工

- **桌面应用**仍由 `antigravity-app` 插件安装和更新。这个插件不带 `desktopApps`，只用 `"desktopApp": "antigravity-app/antigravity"` 引用它（设计第 11 项）。所以桌面应用插件不用改，它已有的审核记录也照常有效。
- **默认窗口**：`antigravity-app` 自己的那个窗口仍用真实 HOME 和原来的登录，Cage 不改它。
- **每个账号**：Cage 新建一个 HOME，路径是 `~/.local/share/cage/apps/antigravity/accounts/<id>/home`，用 Antigravity 自己的登录页登录；密钥环也在这个 HOME 里。
- **共用**：
  - `~/.gemini/GEMINI.md`（全局规则）和 `~/.antigravity/extensions`（扩展）链接到真实 HOME 的那一份，所有账号和默认窗口看到的是同一份。
  - `.gitconfig`、`.config/git`、`.ssh` 总会链接，不需要声明。

## 清单要点（`plugin.json`）

- `kind: guest`、`roles: ["accounts"]`、`engines.cage >= 0.2.9`（`fallbackFiles` 从 0.2.9 起才被认识）。
- `searchClient` 是硬性要求，有两项：
  - MCP 配置写在每个 HOME 的 `mcp_config.json` 的 `mcpServers` 下。Antigravity 新版读 `~/.gemini/config/mcp_config.json`：第一次启动时它把旧位置 `~/.gemini/antigravity/` 下的配置搬过去，留下 `~/.gemini/config/.migrated`，之后只读新位置。旧版读 `~/.gemini/antigravity/mcp_config.json`。清单把新位置写在 `file`、旧位置写在 `fallbackFiles`，Cage 按每个 HOME 里实际存在的文件夹选一个写；
  - 指令块写进 `~/.gemini/GEMINI.md`（共用文件，所以只写真实那一份）。
  
  Antigravity 没有调用前钩子，只能靠指令块引导它用搜索工具，做不到强制。
- 没有 `cli`：Antigravity 只有桌面应用。所以 `cage antigravity <账号>` 会在工作台打开该账号的窗口。

> MCP 配置的两个位置已在 Antigravity 2.35.2 上核实：它的语言服务自带的说明写明全局配置在 `~/.gemini/config/mcp_config.json`，并带有从旧目录搬迁、写 `.migrated` 标记的逻辑。其余路径（`~/.config/Antigravity`、`~/.gemini/GEMINI.md`、`~/.antigravity/extensions`）仍是按公开资料推测的，真正实现前要在**合成环境**里逐项核实。不要在用户正在用的环境上试。

## 服务程序要实现的工具

先用 `cage-plugin` 的 `plugin_scaffold`（模板 `accounts-adapter`）生成骨架，再实现下面三个工具。三个工具都只读 `account.home` 下的文件，不启动应用、不登录、不改数据。

| 工具 | 返回 | 说明 |
| --- | --- | --- |
| `account_identity` | `{logged_in, email, plan}` | 从该 HOME 里 Antigravity 保存的登录信息读出邮箱 |
| `account_quota` | `{status, scope, windows: [{key, label, kind: "model", remaining_percent, resets_at, observed_at}]}` | 每个模型一个窗口；`scope` 是正在用的模型。拿不到就返回 `unavailable`，不要猜 |
| `account_events` | `{events: [{kind, model, at}]}` | 可选：最近的请求失败。只有 `kind: "quota"` 可能触发切换 |

## 和旧插件的差别

| 旧插件 | 新框架 |
| --- | --- |
| 添加、列出、打开、停止、改名 | 由框架统一提供：工作台面板、`cage antigravity <账号>` |
| 按剩余阈值自动切换，检查间隔可调 | 取消阈值切换：只在额度读数确认用完时切换；读取频率和 Claude 一样（每个账号每分钟最多一次） |
| 切换后关闭用完的账号 | 保留为可选项，默认关；永远不关默认窗口 |
| 账号数据 | 不导入。在新面板里重新登录各个账号（设计第 7 项） |

## 替换步骤（由用户自己决定何时做）

1. 安装新插件（真正的版本要带 `server.py`）。
2. 在新的 "Antigravity 账号" 面板里逐个登录。
3. 确认：
   - 每个账号窗口的邮箱正确，互不串号；
   - 关掉再开不用重新登录；
   - 会话里能看到并使用 `computer` 下的搜索工具。
4. 用户自己卸载旧插件。框架不会自动卸载或修改旧插件。
