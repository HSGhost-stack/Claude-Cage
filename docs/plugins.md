# 插件

Cage 的核心路线是把 Claude 的运行外壳关在轻量化的本地隔离环境中，再通过标准 [MCP](https://modelcontextprotocol.io) 插件，让 Claude 安全、受控地使用本机或环境内能力（比直接暴露 SSH 更安全）。

在 Cage 中，**插件 = MCP + 扩展**，分别对应「给 Claude 的能力」与「定制 Cage 工作台」，一个插件可以两者兼有：

| 用途 | 做什么 | 清单里的写法 |
| --- | --- | --- |
| 给 Claude 的能力（MCP） | 提供工具，让环境里的 Claude 安全、受控地获得本机或环境内的能力 | `contributes.mcpServers` |
| 定制 Cage（扩展） | 在 Cage 侧栏加一个自己的沙箱页面，扩展工作台界面与工作流 | `contributes.views` |
| 运行桌面应用 | 在环境里安装并运行厂商的官方桌面应用，默认跟随最新版本 | `contributes.desktopApps` |

工具由标准的 [MCP](https://modelcontextprotocol.io) 服务提供，通过标准输入输出通信，用任何语言都能写。页面是普通的 HTML，运行在沙箱里。所有社区插件通过开放的插件市场 [cage-plugins](https://github.com/Lee-xeo/cage-plugins) 与 Cage 主仓库解耦协作：社区在市场持续贡献 MCP 工具与页面扩展，Cage 维护团队专注于隔离环境、网络与工作台本身。日常安装、权限管理与使用说明也见[插件与插件市场指南](guide/plugins.md)。

插件可以运行在两个地方，由清单的 `kind` 决定：

| `kind` | 运行位置 | 适合 |
| --- | --- | --- |
| `host` | 你的电脑 | 需要电脑本身的能力：屏幕、键鼠、本机文件和程序 |
| `guest` | 环境内 | 只在环境里做事：查看状态、处理环境里的文件、安装在环境里的服务 |

## 使用

### 安装

在侧栏打开「插件」，先打开总开关，再进入「插件市场」选择插件安装。市场的内容来自 [cage-plugins](https://github.com/Lee-xeo/cage-plugins) 仓库：应用读取其中的索引，下载压缩包并核对 SHA-256 后安装。读取和下载走电脑自己的网络，遵循系统代理设置。

也可以手动安装：把插件目录放进配置目录的 `plugins/` 下（默认 `~/.claude-cage/plugins/<插件名>/`），然后在插件页点击「重新加载」。

- **默认预装插件**：应用初始化时会自动部署随包附带的默认预装插件（`cage-plugin` 插件工坊与 `use-cage` 控制 Cage），状态保存在配置目录的 `default-plugins.json` 中（属于个人数据，升级与重装时保留）。默认预装插件支持停用和卸载；用户卸载后后续更新不再强制装回，可随时在插件设置中一键恢复。若未本地修改过文件，应用升级时会自动平滑更新默认预装插件（旧版保留于 `plugins-removed/`）。其中 `cage-plugin` 同步进环境时使用中性目录名并附带脱敏后的市场索引快照供 `search_plugins` 检索；`use-cage` 通过仅绑定本机回环地址的一次性随机令牌提供窄口白名单接口，不接触共享目录、网络出口、插件授权与密钥，且扩展启停/重载工具硬编码禁止「始终允许」。
- **草稿审核与安装**：通过 `cage-plugin` 提交的自定义插件草稿会冻结在环境内 `~/.local/share/plugin-submissions/` 中，不会直接写入宿主机 `plugins/`。用户可在工作台插件侧栏的「待审核草稿」中只读检查每个文件、确认运行位置（`guest` 或 `host`）后一键转译安装并重载；覆盖同名插件时旧版移入 `plugins-removed/`。审查页列出与已安装版本的差异：改动了哪些文件（点开看逐行差异，单个文件超过 4000 行时显示整个文件），权限、运行位置、设置项、页面可打开的网址有变化时单独用红框标出，并写明原有的「始终允许」和你填写的设置会保留还是清除（规则见「授权」和「设置与密钥」）。
- **校验就是加载检查**：插件工坊的 `plugin_validate` 和 `plugin_submit_draft` 除了自己的静态检查，还会由 Cage 做一遍和正式加载完全相同的检查：
  - 环境内插件：在环境里另开一个临时目录把草稿真正启动一次，读取工具和提示词列表，检查禁用词、输入模式能否注册、工具名和提示词名是否与内置或已装插件重名，然后关掉并删除临时目录。电脑上不运行草稿的任何代码。
  - 主机插件：只检查清单里声明的工具（见「声明工具」），不运行任何代码。
  - 这项检查跑不起来（例如读不到草稿）时按不通过处理，不会放行。安装时对你审查过的那份副本再检查一遍，不通过就拒绝安装，原来的版本保持不变，草稿保留在待审核列表里。
- **报错写清楚位置**：命中禁用词时，报错写明是哪个工具（或提示词）、哪个字段（例如 `inputSchema.properties.path.description`）、命中了哪个词，并给出改写建议；一个工具命中，整个插件都会被拒绝。
- **安装要么成功、要么不变**：新版本放好后会立即加载；如果它因为自身原因加载失败（禁用词、工具与声明不一致、重名、启动失败），旧版本自动恢复，失败的新版本移到 `plugins-removed/<插件名>-<时间>-failed`。缺少设置、缺少项目目录、缺少本机程序或 Cage 已锁定不算失败，插件照常装好、等你处理。
- **替换装载失败的旧版本**：已安装的版本加载失败时，新版本（草稿或市场）直接替换它，不需要先卸载，也不再要求二次确认（覆盖默认预装插件仍要确认）。市场上的插件即使版本号相同，也会提供「重新安装」。
- **开发模式**（只限环境内插件，同一个草稿）：你审查并安装过一次的环境内草稿可以使用开发模式。它**默认关闭**，在插件详情页手动打开后才生效。打开后，Claude 再提交这个草稿时，只要运行位置、权限、设置项、页面可打开的网址和桌面应用都没变，新版本通过加载检查后会自动安装并重新加载，不再逐版审查；有任何变化就照常留在待审核草稿里等你审查。之后你又审查安装同一个草稿的新版本时，开关保持你选的状态；改成以主机方式安装时会关闭。开发模式可以随时在插件详情页关闭。以主机方式安装的插件、来自市场或默认预装的插件没有开发模式，每个版本都要审查。正在运行的 Claude Code 会话里，同名工具会直接用上新代码，新增或改名的工具要新开会话才看得到。
- 卸载或更新时，原来的插件目录不会被删除，而是移到配置目录的 `plugins-removed/` 下。
- 每个插件可以单独停用，包括内置的命令插件和内置的项目搜索插件。停用的插件不启动，工具不再提供给 Claude，页面也不再显示；文件保留在原处。内置插件随 Cage 安装和卸载，不能单独卸载。
- 主机插件的程序启动时使用与终端相同的 `PATH`，清单里可以直接写 `python3`、`node`、`npx`、`uvx` 等命令；从桌面打开应用时也按终端的 `PATH` 查找这些命令。本机缺少 `uv`、`uvx`、`npx`、`node` 或 `python3` 等运行环境时，插件详情页会提示缺少的程序名称与安装入口，安装后点击「重新加载插件」即可生效。
- 环境内插件的文件在启动时同步到环境里的 `~/.local/share/plugins/<插件名>/`，程序在那里运行。清单 `plugin.json` 不会同步过去。
- 插件市场按分类展示插件，分类由插件在清单的 `categories` 里声明。
- 基于开源项目的插件，详情页的「上游项目」列出项目名、版本、许可证和项目地址；「信息」栏还会显示市场索引声明的运行环境（`runtime`）与支持的系统。这些信息来自市场索引，只用于展示。
- 市场里部分主机插件（如 `blender`）在第一次启动时由 `uv` 或 `npx` 获取上游程序的固定版本，因此需要先在本机安装 [uv](https://docs.astral.sh/uv/) 或 Node.js；文档与办公类等环境内插件直接复用环境内的 Python 3 或 Node.js，按锁定哈希校验依赖，无需在本机安装额外运行环境。

### 授权

主机插件以你的用户权限在电脑上运行，不受环境的隔离保护。是否放行由你决定，决定可以被记住：

- 调用前弹出确认窗口，显示插件、工具和参数。可以拒绝、只允许这一次，或选择「始终允许」。
- 「始终允许」按插件记录，覆盖该插件的全部工具；内置的命令插件按项目记录。记住之后不再询问，应用重启后依然有效。
- 授权可以在插件详情页的「授权与权限」里查看、授予和撤销，撤销后立即恢复逐次询问。从市场安装时也可以勾选「安装后始终允许」。
- 升级插件时（草稿、市场、默认预装都一样），如果新版本的运行位置不变、声明的权限集合完全相同，原有的「始终允许」保留；权限有任何增减或运行位置变了，授权撤销，回到逐次询问。如果新版本加载失败、旧版本被恢复，旧版本的授权也一并恢复。卸载插件时授权一并清除。
- 声明了 `network`（访问网络）的插件调用时弹出「申请联网」，同样可以选「始终允许」，记住后这个插件联网也不再询问；升级时和其他权限一样，权限集合不变就保留授权。也可以在设置的能力表里把「插件联网」改为始终允许，对所有插件生效。弹窗会写明联网从哪里发出：电脑上的插件从这台电脑直接联网，环境内的插件走 Cage 环境的网络出口。
- Claude 在电脑上运行的命令申请联网时，弹窗也有「始终允许」：选了以后能力表里的「申请联网」改为始终允许，之后申请联网的命令直接联网，不再询问；在能力表里可以改回询问。没有申请联网的命令仍然被拦截。
- 插件自己的页面调用工具，与 Claude 调用工具用的是同一份授权。
- 环境内插件如果没有声明任何权限，调用时不询问：它只在 Claude 本来就能操作的环境里行动。
- Windows 的确认窗口只有允许和拒绝两个按钮，「始终允许」在插件详情页里设置；内置的命令插件在详情页按项目设置，只能选择已打开的项目。
- 确认窗口 2 分钟没有回答，按拒绝处理。
- 参数超过 4000 字节，或含有控制字符、不可见的格式字符时，不弹出确认窗口，直接拒绝，即使已经「始终允许」：这样的请求无法在窗口里完整显示。较长的内容请写进文件，再把文件路径传给工具。唯一的例外是转接本机 MCP 的插件（见下文）：能力表判定为始终允许、不需要弹窗时，不检查长度；需要弹窗时照样检查。
- Linux 上弹出确认窗口需要 `zenity` 或 `kdialog`，两者都没有时，需要确认的调用一律被拒绝。
- 手动删除插件目录不会清除授权；之后装回同名插件，会沿用原来的授权。在插件页卸载才会一并清除。

授权记录保存在配置目录的 `host-grants.json`，属于个人数据，更新和重装应用时保留。

### 设置与密钥

插件可以在清单里声明需要你填写的设置，例如服务地址或访问令牌。声明了设置的插件，详情页多一个「设置」标签：

- 必填设置没有值时，插件照常列出，状态为「需要配置」，但不启动；填好并保存后自动启动。
- 保存后插件会重新启动，新值在下次启动时生效。值以环境变量交给插件的程序，不写在命令行里。
- 密钥类型的设置用你的 Cage 账户加密保存在配置目录的插件密钥库 `plugin-vault.json`（Windows 上再用系统的 DPAPI 绑定到当前用户），保存后不再显示，只能替换或清除。其他设置保存在 `plugin-settings.json`。0.2.5 之前保存在 `plugin-secrets.json` 里的密钥，第一次解锁后自动复制进密钥库，插件照常收到原来的值。旧文件原样保留、不做任何修改，0.2.5 及以后的版本也不再读写它，因此退回 0.2.4 或更早的版本时仍能读到这些密钥；只是升级后更换过的值，在旧版本里会是升级前的值。确认不再退回旧版本后，可以在设置的「密钥」页点击「清理旧版密钥文件」删除它（删除后无法恢复，再退回旧版本就需要重新填写密钥类设置）。外部 Agent 入口不能执行这个操作。
- Cage 锁定时读不到密钥：用到密钥的插件会停止，解锁后自动重新启动；锁定期间也不能保存密钥。
- 环境内插件同样可以收到密钥，但密钥会离开这台电脑，环境内以同一用户运行的其他程序（包括 Claude）也可能读到它。每次为环境内插件保存密钥前，都需要你在确认窗口中确认这一风险。
- 升级插件时，如果新版本的运行位置不变、设置项的 `id`、`env` 和 `type` 都相同，你填写的设置（含密钥）保留；否则清空，需要重新填写。环境内插件的设置本来就会交给环境；主机插件没有开发模式，每个版本都由你审查，所以保留设置不会让未经审查的代码在电脑上拿到密钥。
- 在插件页卸载插件时，它的设置一并清除。手动删除插件目录不会清除设置。

## 开发

### 目录

```
my-plugin/
├── plugin.json      清单
├── i18n.json        多国语言说明（上架插件市场必需）
├── icon.svg         图标，可省略
├── server.py        MCP 服务
└── view/            页面，可省略
    ├── index.html
    ├── app.js
    └── style.css
```

目录里只能有普通文件和文件夹，不能有链接。从市场安装、同步到环境、页面读取文件和读取图标时都会检查；手动放进来的主机插件不检查这一点，但同样不应包含链接。

### 清单 `plugin.json`

```json
{
  "name": "system-status",
  "displayName": "System Status",
  "version": "0.1.0",
  "description": "Shows processor load, memory and disk use.",
  "icon": "icon.svg",
  "engines": { "cage": ">=0.2.0" },
  "kind": "guest",
  "permissions": [],
  "categories": ["system"],
  "contributes": {
    "mcpServers": [
      { "id": "status", "command": ["python3", "server.py"] }
    ],
    "views": [
      { "id": "status", "title": "System Status", "icon": "icon.svg", "entry": "view/index.html", "server": "status" }
    ]
  }
}
```

| 字段 | 必需 | 说明 |
| --- | --- | --- |
| `name` | 是 | 小写字母、数字和连字符，必须与目录名相同，不超过 40 个字符 |
| `displayName` | 否 | 界面上显示的名称，省略时用 `name`，不超过 80 个字符 |
| `version` | 是 | 版本号，写成 `1.2.3` 的形式。上架时由打包脚本检查格式 |
| `description` | 是 | 一句话说明，不能为空 |
| `icon` | 否 | 插件目录内的一张 PNG 或 SVG 图片，不超过 256 KB。文件不存在或超过大小时不报错，只是不显示 |
| `engines.cage` | 是 | 需要的应用版本：`>=X.Y.Z`，或 `^X.Y.Z`（该版本起、到下一个不兼容版本之前）。不满足时插件会列出，但不启动 |
| `kind` | 是 | `host` 或 `guest`，见上文 |
| `platforms` | 否 | 仅主机插件：支持的系统 `darwin`、`linux`、`windows`，省略表示都支持 |
| `permissions` | 是 | 插件会做的事，必须写明，没有就写空列表。可选值：`files`（读写文件）、`commands`（运行命令）、`screen`（查看屏幕）、`input`（控制键盘和鼠标）、`network`（访问网络）。环境内插件只需声明越出环境的能力 |
| `categories` | 否 | 插件在市场里所属的分类，最多 3 个，见下表。需要 `engines.cage` 至少为 `0.2.0`：更早的应用不认识这个字段，会拒绝整份清单 |
| `contributes.platform` | 否 | 使用 Cage 的密钥库与节点出口，见下文「密钥与节点出口」。`engines.cage` 至少为 `0.2.5` |
| `roles` | 否 | 插件替 Cage 担任的角色：`search`（见「项目搜索与搜索提供者」，只能是主机插件）或 `accounts`（见「账号适配器」，只能是环境内插件）。`engines.cage` 至少为 `0.2.2` |
| `contributes` | 是 | 插件提供的内容，见下 |

清单里不能有其他字段，嵌套对象里也一样。字段名区分大小写。

`categories` 的可选值：

| 值 | 分类 |
| --- | --- |
| `desktop` | 桌面控制：屏幕、键鼠、窗口 |
| `developer` | 开发 |
| `system` | 系统与状态 |
| `network` | 网络 |
| `files` | 文件 |
| `productivity` | 效率 |
| `example` | 示例 |

应用遇到不认识的分类时保留但不显示，所以市场以后新增分类，不会让旧版应用拒绝插件。这只针对分类的值：`categories` 字段本身从 0.2.0 起才被认识，`engines.cage` 低于 `0.2.0` 的插件写了它，在更早的应用里会显示为兼容，安装时却因清单含未知字段而失败。上架到市场的插件只能使用上表中的值。

`contributes.mcpServers[]`：

| 字段 | 说明 |
| --- | --- |
| `id` | 小写字母、数字和连字符，插件内唯一，不超过 40 个字符 |
| `command` | 程序和参数。带路径的程序从插件目录算起；不带路径的，插件目录里有同名文件时用这个文件，否则按 `PATH` 查找。参数中可使用 `${PROJECT_DIR}` 占位符，启动时替换为当前打开的项目目录（主机插件为本机路径，环境内插件为环境内挂载路径；可执行文件名本身不替换）。切换项目时只在后台重新启动用到该占位符的插件，其他插件及其进行中的调用不受影响；当前项目不是从本机共享的文件夹（未打开项目、环境默认目录等）时，这类插件不启动并显示原因，不会改用其他项目的目录 |

| `tools` | 声明服务提供的工具，见下面的「声明工具」。转接本机 MCP 的插件不能写 |

目前每个插件最多一个 MCP 服务。写了多个服务的插件会列出并显示原因，但不启动。

#### 声明工具 `tools`

`tools` 列出服务提供的每个工具，内容就是它的 `tools/list` 原样返回的样子：`name`、可选的 `title` 和 `description`、`inputSchema`（必须是 `"type": "object"` 的 JSON Schema 对象）、可选的 `outputSchema`（同样必须是对象）、`annotations` 和 `_meta`（比较时只看 `_meta.ui.visibility`）。最多 64 个工具，每个不超过 64 KB；空列表 `[]` 表示服务不提供工具。需要 `engines.cage` 至少为 `0.2.2`。

- **主机插件必须声明**（从草稿以主机方式安装时缺少声明会被拒绝）。审查时看的就是这份声明；校验只检查声明，不运行代码。
- 声明本身也按「工具的命名和说明」检查：命中禁用词、输入模式不是对象、工具名重复的声明无法通过。
- 插件每次启动时，Cage 把实际的 `tools/list` 与声明逐项比较（名称、标题、说明、输入和输出模式、注解、给谁用），不一致就拒绝加载，并列出差异，例如「tool x is offered but not declared」「tool y: inputSchema.properties.path.type differs (declared "string", offered "number")」。
- 环境内插件可以不声明；声明了也按同样规则比较。
- 插件市场里没有声明的已有主机插件照常可以安装和加载，市场页和详情页会提示：装好第一次运行之前无法核对它会提供哪些工具。
- 插件工坊的 `plugin_scaffold` 会为模板工具写好声明；`plugin_validate` 加上 `update_declaration: true` 会在环境里启动服务，把它的 `tools/list` 写回 `extension.json`。只能在电脑上运行的服务，需要手写声明。

主机插件的程序继承应用的环境变量，但不包括应用自己的变量；环境内插件的程序只拿到 `HOME`、`USER`、`LOGNAME`、`SHELL`、`PATH`、`LANG`、`LC_ALL`、`TZ`。两种插件都会另外拿到 `contributes.settings` 里设置的值。

`contributes.settings[]`（需要 `engines.cage` 至少为 `0.2.0`，最多 20 项）：

| 字段 | 必需 | 说明 |
| --- | --- | --- |
| `id` | 是 | 小写字母、数字和连字符，插件内唯一，不超过 40 个字符 |
| `title` | 是 | 表单里显示的名称，不超过 80 个字符 |
| `description` | 否 | 显示在名称下方的说明，不超过 500 个字符 |
| `type` | 是 | `string`（文本）、`secret`（密钥，加密保存、不再显示）、`boolean`（开关，值为 `true` 或 `false`）或 `choice`（从 `choices` 中选一个） |
| `env` | 是 | 交给程序的环境变量名：大写字母开头，只含大写字母、数字和下划线，不超过 64 个字符，插件内唯一。不能是 `HOME`、`USER`、`LOGNAME`、`SHELL`、`PATH`、`LANG`、`LC_ALL`、`TZ`，也不能以 `LD_` 或 `DYLD_` 开头 |
| `required` | 否 | 为 `true` 时，没有值的插件不启动 |
| `default` | 否 | 用户没有填写时使用的值。密钥不能有默认值；开关只能是 `true` 或 `false`，没有默认值时为 `false`；选择必须是 `choices` 之一 |
| `choices` | 选择类型必需 | 可选的值，1 到 20 个，各不相同，每个不超过 80 个字符 |

值不超过 8192 字节，不能含有换行或 NUL。没有值且不是必填的设置不设置环境变量。

```json
"settings": [
  { "id": "url", "title": "Server address", "type": "string", "env": "NOTES_URL", "required": true },
  { "id": "token", "title": "Access token", "type": "secret", "env": "NOTES_TOKEN", "required": true }
]
```

环境内插件的值在启动时经 SSH 标准输入写入环境里只有该用户能读的临时文件 `~/.local/share/plugins/<插件名>.env`，启动脚本读取后立即删除，不会出现在命令行或进程参数里。

`contributes.views[]`：

| 字段 | 必需 | 说明 |
| --- | --- | --- |
| `id` | 是 | 小写字母、数字和连字符，插件内唯一，不超过 40 个字符 |
| `title` | 是 | 侧栏和标题里显示的名称，不超过 80 个字符 |
| `entry` | 是 | 插件目录内的 HTML 文件。页面只能加载它所在文件夹里的文件 |
| `icon` | 否 | 格式同顶层 `icon`。目前侧栏显示的是插件的顶层图标，这个字段为以后预留 |
| `server` | 否 | 页面可以调用的 MCP 服务的 `id`。省略表示纯静态页面 |
| `openUrls` | 否 | 页面可以请求打开的地址模式，见下 |
| `presentation` | 否 | 展示方式：`page`（默认，作为独立工作区页面打开）或 `floating`（作为可拖动、可收起的半透明毛玻璃浮窗悬浮在工作台上）。需要 `engines.cage` 至少为 `0.2.1` |
| `width` | 否 | 仅 `presentation: "floating"` 可用：浮窗初始宽度（CSS 像素，范围 `220`–`720`），需要 `engines.cage` 至少为 `0.2.1` |
| `height` | 否 | 仅 `presentation: "floating"` 可用：浮窗内容区初始高度（CSS 像素，范围 `100`–`720`），需要 `engines.cage` 至少为 `0.2.1` |

清单里的文件路径不超过 200 个字符。

`openUrls` 的写法：

- 协议为 `https://` 加明确的主机名，或 `http://127.0.0.1`、`http://localhost`。`https://localhost` 不合法。
- 必须写路径，至少是 `/`：`https://example.com` 不合法，要写 `https://example.com/*`。
- 端口可以写数字或 `*`。不写端口只匹配默认端口，所以 `http://localhost/*` 只匹配 80 端口，本机服务通常要写 `http://localhost:*/*`。
- 路径只能在结尾用 `*`。匹配时会连同查询串一起比较，所以要放行带查询串的地址，路径要以 `*` 结尾。

`contributes.desktopApps[]`（只用于环境内插件，需要 `engines.cage` 至少为 `0.2.1`，最多 4 个）：

插件可以让 Cage 在环境里安装并运行厂商的官方桌面应用，像 Claude Desktop 一样在侧栏打开、显示在自己的画面中。插件只描述**去哪里取最新版本、怎样启动**；下载、验签、安装、更新、卸载这些需要管理员权限的步骤都由 Cage 完成，插件自己的程序不会获得管理员权限。安装和“更新应用”会获取厂商当时发布的最新应用版本。

| 字段 | 必需 | 说明 |
| --- | --- | --- |
| `id` | 是 | 小写字母、数字和连字符，插件内唯一 |
| `title` | 是 | 侧栏和应用顶部显示的名称，不超过 80 个字符 |
| `icon` | 否 | 插件内的 PNG 或 SVG |
| `source` | 是 | 最新版本从哪里来，见下表 |
| `command` | 是 | 启动应用的程序和参数。`apt`、`deb` 来源写软件包安装的绝对路径（位于 `/usr` 或 `/opt` 下）；`archive` 来源写压缩包内的相对路径 |
| `schemes` | 否 | 厂商登录完成后返回应用使用的链接协议，最多 4 个。Cage 浏览器遇到这些链接时交给正在运行的应用。不能使用 `http`、`https`、`claude` 等保留协议，也不能与其他插件重复 |
| `packages` | 否 | 应用另外需要的 Debian 软件包，最多 40 个 |

`source` 的三种写法：

| `type` | 字段 | 安装与更新 |
| --- | --- | --- |
| `apt` | `repository`、`suite`、`components`、`key`、`fingerprint`、`package` | 下载 `key` 并核对 40 位大写的完整指纹 `fingerprint`，不符即停止；再从签名软件源安装 `package`。厂商的软件包安装时自己登记了同一个软件源的，以厂商的登记为准，避免 apt 因重复登记拒绝更新 |
| `deb` | `resolve`、`hosts` | 运行解析程序取得最新 `.deb` 的地址，下载后用 apt 安装 |
| `archive` | `resolve`、`hosts` | 运行解析程序取得最新 `.tar.gz` / `.tar.xz` 的地址，解压到新的版本目录，确认启动程序存在后再切换；保留上一个版本。压缩包里只有一个顶层文件夹时，`command` 从该文件夹内算起 |

解析程序 `resolve` 是插件内一个独立的 `.py` 或 `.sh` 文件（可带参数），以环境内的普通用户、干净的环境变量运行，第一个参数是处理器（`amd64` 或 `arm64`），须在 90 秒内向标准输出打印一个 JSON 对象：

```json
{ "version": "2.35.0", "url": "https://dl.example.com/2.35.0/linux-arm/App.tar.gz", "sha256": "可选，64 位十六进制" }
```

`url` 必须是 `https`，主机名必须是 `hosts` 中列出的官方下载站点之一；厂商发布了校验值时请一并给出 `sha256`。

桌面应用安装和更新期间，维护代理会逐个检查请求的目标主机。默认仅放行 Debian 软件源、GitHub、`downloads.claude.ai` 等内置维护域名；设置 `source.hosts` 只约束解析程序返回的安装包地址，**不会**自动放行维护代理。如果插件访问额外的厂商站点（例如 Codex 和 Antigravity），只有与 Cage 已审核版本内容完全一致的插件，才能在本次安装或更新中通过 HTTPS 443 访问对应站点。

#### 新增或更新桌面应用插件时的上架前检查

新增 `contributes.desktopApps` 插件，或对已审核的桌面应用插件做**任何文件改动**（包括仅替换图标、修改翻译或升级版本号，都会改变 `hostbridge.PluginDigest`）时，必须逐项完成以下核对，避免插件上架后用户在“下载并安装”阶段触发维护代理 403 或破坏其他软件安装：

1. **先同步主程序摘要与放行域名，再上架插件并对齐 `engines.cage`**：
   - 先用市场索引的 SHA-256 核对归档，审阅 `plugin.json`、解析程序以及实际下载链路（含 HTTP 重定向）经过的全部精确 HTTPS 443 主机名。
   - 用 `hostbridge.PluginDigest` 计算解压后插件目录的内容摘要，将摘要与精确主机名更新到 [桌面应用安装策略](../internal/workbench/desktop_app_sources.go)。Cage 在开始安装或更新时使用同一种算法核对本机文件。
   - 对已对外分发且内容已审核的历史版本，在 `reviewedDesktopApps` 中保留其摘要，避免尚未更新插件的老用户点击安装/更新时触发 403。
   - **禁止在包含对应摘要与域名放行的 Cage 版本发布之前，提前把依赖额外下载域名的插件合入插件市场**；插件清单中的 `engines.cage` 必须不低于实际包含该放行规则的 Cage 版本，避免旧版 Cage 安装插件后无法下载应用。
2. **必须经由真实维护代理端到端实装验证（不能只单独测试 `curl` 或 `resolve.py`）**：
   - 在隔离的 Debian 环境中，通过 Cage 真实的维护代理走通“首次下载并安装 → 更新应用 → 卸载后重装”，核对签名密钥指纹、实际下载包体（含大包断点续传）与可执行文件权限。
   - **跨应用共存与失败回滚检查**：安装 `apt` 类桌面应用（如 Codex）后，再安装或更新其他桌面应用（如 Antigravity、Claude Desktop）或执行其他维护任务，确认第三方 `sources.list.d` 已被隔离、不会引发 `apt-get update` 403 警告或失败；并确认首次 `apt` 安装中途失败时不会残留损坏的 `.list` 文件。
3. **核对桌面交互与数据保留**：
   - 验证应用启动、窗口尺寸同步（`resize`）、剪贴板与文件选择、自定义 `schemes` 登录回调，以及更新/卸载后用户登录与配置目录完整保留。

应用以环境用户本人的主目录运行，可以使用已共享的项目；它的登录凭据保存在单独的密钥环里。应用使用 Cage 的剪贴板、文件选择、上传与输入法，打开的网页进入 Cage 浏览器。卸载只删除应用文件以及安装时登记的软件源和密钥，登录、设置和项目保留在环境中。

#### 旧格式

没有 `contributes` 的清单是旧格式，继续可用，等同于一个主机插件带一个 MCP 服务：

```json
{
  "name": "clock",
  "version": "0.1.1",
  "description": "Tells the current time on this computer.",
  "platforms": ["darwin", "linux", "windows"],
  "permissions": [],
  "command": ["python3", "server.py"],
  "icon": "icon.svg"
}
```

旧格式里不能写 `engines`、`kind`（`host` 除外）和 `activationEvents`，可以写 `categories`。旧格式无法声明版本要求，写了 `categories` 的旧格式清单在 0.2.0 之前的应用里无法加载；需要兼容这些版本时不要写分类。

### 多国语言说明 `i18n.json` 与作者归属

Cage 界面会按当前软件界面语言自动展示插件的名称与说明（精确匹配语言代码，再按主语言码回退，未命中时回退到 `plugin.json` 中的英文 `displayName` 与 `description`）。

多语言翻译放在插件目录内的 `i18n.json`（不写进 `plugin.json`，以兼容较早版本的 Cage）：

```json
{
  "zh-CN": {
    "displayName": "系统状态",
    "description": "在独立页面和 Claude 工具中展示当前环境的处理器负载、内存与磁盘使用情况。"
  },
  "zh-TW": {
    "displayName": "系統狀態",
    "description": "在獨立頁面與 Claude 工具中顯示目前環境的處理器負載、記憶體與磁碟使用情況。"
  }
}
```

- 每个语言条目支持 `displayName`（可选，最多 80 字符）和 `description`（必需，最多 600 字符），且不得包含保留词或控制字符。
- 提交到官方插件市场 [cage-plugins](https://github.com/Lee-xeo/cage-plugins) 时：
  - `i18n.json` 必须完整覆盖 Cage 支持的全部 15 种界面语言（`zh-CN`、`zh-TW`、`ru`、`ar`、`fa`、`ko`、`es`、`my`、`be`、`ps`、`prs`、`am`、`so`、`ti`、`fr`，与 `internal/uilocale/languages.json` 一致）。
  - 需在市场仓库根目录的 `authors.json` 中登记插件名与贡献者的 GitHub 用户名；市场客户端对官方维护的插件显示「Cage 官方」，对社区贡献插件直接显示 GitHub 用户名。

### 转接本机 MCP（只有清单的插件）

有些工具本身就是电脑上已经在运行的 MCP 服务，例如 IDE、数据库客户端或设计工具自带的服务。环境里的客户端连不上电脑的端口（这是隔离设计），所以不必为它写一个转发程序：写一份清单就行。这类插件**没有代码**，Cage 自己连到服务上，把它的工具转给环境里的客户端。不运行任何第三方代码，所以「未审查的主机插件代码不在电脑上运行」的规则依然成立。

下面以一个本机工具自带的 MCP 服务为例（插件名 `local-tool`）。Cage 本身不包含任何针对具体工具的逻辑，这类插件也不内置、不预装；换成别的工具，改一下地址和端口来源即可。

```json
{
  "name": "local-tool",
  "displayName": "本机工具",
  "version": "1.0.0",
  "description": "把每个已打开项目里本机工具的 MCP 服务转给 Claude。",
  "engines": { "cage": ">=0.2.2" },
  "kind": "host",
  "permissions": [],
  "categories": ["developer"],
  "contributes": {
    "mcpServers": [
      {
        "id": "local-tool",
        "proxy": {
          "host": "127.0.0.1",
          "path": "/mcp",
          "portFile": { "path": "service/port.json", "field": "port" },
          "waitSeconds": 15
        }
      }
    ]
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `proxy.host` | 只能是 `127.0.0.1`、`::1` 或 `localhost`。其他地址在校验时直接拒绝；连接时再检查一次，只连本机回环地址，不经过代理 |
| `proxy.path` | 服务的 MCP 地址路径，省略为 `/` |
| `proxy.port` | 固定端口。和 `portFile` 二选一 |
| `proxy.portFile` | 端口写在每个共享项目里的一个 JSON 文件中：`path` 是相对项目根目录的路径（用 `/`，不能含 `..`，链接不能指到项目外，文件不超过 64 KB），`field` 是端口所在的字段，嵌套对象用点号，例如 `server.port`；值可以是数字或数字字符串。**每次连接前都会重新读取**，因为这类服务的端口会变：例如服务默认用 18080，被占用就往后挪 |
| `proxy.waitSeconds` | 服务断开（例如被转接的程序重启）时，调用最多等多少秒重连，0–50，默认 15。等不到就立刻返回「服务暂不可用，正在重连，请稍后重试」 |

规则：

- `kind` 必须是 `host`，`permissions` 必须是空列表，`mcpServers` 只能有这一项，并且不能再有 `views`、`uriHandlers`、`desktopApps`、`settings` 或 `roles`。`engines.cage` 至少 `0.2.2`。
- **名字**：插件以自己的 `name` 注册给客户端，工具因此叫 `mcp__local-tool__get_state` 这样的名字，项目里现有的技能可以直接用。`name` 不能是 `computer`。
- **每个项目各连各的**：每个共享项目单独一条连接，按项目读自己的端口文件。主工程和克隆工程各开着一个这样的工具时，各连各的端口。两个项目的端口文件写着同一个端口时，以文件更新时间较新的为准：另一个文件是已经关掉的那个编辑器留下的。
- **客户端怎么区分项目**：Claude Code 按启动目录区分。Cage 把插件写进环境里每个 Claude Code 配置的 local scope，也就是 `.claude.json` 的 `projects[<项目文件夹>].mcpServers[<插件名>]`，指向桥上的 `/proxy/<插件名>/<项目键>`（项目键是电脑上项目路径的哈希，不带路径本身）。local scope 优先于项目里 `.mcp.json` 的同名服务器，所以不用改项目文件，原来那个连不上的条目被覆盖。在项目根目录启动的 Claude Code 连自己项目的服务；git 仓库按仓库根目录匹配，SVN 等其他工程只按启动目录匹配。
- **哪些项目会拿到**：用 `portFile` 时，只给端口文件存在、或以前连上过的项目，免得别的项目里也出现这个服务；用固定端口时，所有共享项目都给。配置每分钟刷新一次，项目增减时立即刷新；插件停用、卸载或关闭主机工具时，Cage 写的条目全部收回。你自己在 local scope 写的同名服务器不会被覆盖或删除。
- **工具列表**：每次连上时现读工具列表并按上面的保留词规则检查，通过的列表按项目缓存在 Cage 配置目录的 `host-proxy/`。服务没开时，客户端仍能看到缓存的工具，调用时先等再报暂不可用；从来没连上过的插件不提供工具，插件页显示「等待服务」，Cage 大约每 10 秒探测一次，服务起来后自动检查并启用。服务通知工具变化时会重新读取并检查。只转接工具，不转接 prompts 和 resources。
- **保留词**：转接来的任何一个工具命中保留词，**整个插件**拒绝加载（所有项目一起停用、缓存清掉），报错写明是哪个工具、哪个字段、哪个词。规则和普通插件一样：一个说自己在虚拟机里运行的服务，不应该再被转接进环境。
- **重连**：调用失败或连接已断时，Cage 在后台重连，每次重连前现读端口文件。只有确定请求没送到服务时（连接被拒绝，或服务已经不认识原来的会话，例如重启后），调用才会自动重发一次；调用进行到一半连接断开时，不会重发，而是告诉 Claude 无法确认这次调用是否已执行。返回给 Claude 的信息不含端口、地址等电脑信息。
- **授权与安全**：调用在能力表里归为「本机开发服务」，默认始终允许，不弹窗；你把它改成询问后，每次调用按普通插件弹窗。结果和其他主机插件一样脱敏。服务的端口**不会**加入命令能连接的端口白名单：是 Cage 自己去连，不经过带标记的命令进程。命令能连的本机端口只有你在设置里手动添加的那些，插件不能声明端口。
- **已知缺口**：服务本身不受出网保护的拦截。如果转接的服务提供能执行任意代码的工具，这些代码以你的权限在那个程序里运行，也能联网。插件页会如实写明这一点。
- **安装与校验**：沿用插件草稿和市场的安装流程。插件工坊在环境里连不到电脑上的服务，所以 `plugin_validate` 只检查清单，并给出提示；`plugin_scaffold` 的 `proxy-mcp` 模板生成这样的清单。安装时 Cage 会连一次每个能找到端口的共享项目的服务，跑完整的加载检查（工具列表和保留词），没通过就拒绝安装；服务都没开时照常安装，标为「等待服务」。

### 密钥与节点出口

插件可以把 API 密钥等凭据交给 Cage 保管，并把每个凭据的网络流量绑定到某个代理节点。插件只拿到凭据的名称（`<插件名>/<id>`，称为句柄），值留在电脑上。这些能力对所有插件都一样，Cage 不认识具体插件。完整的接口约定（请求与响应、错误码）以本节为准。

#### 声明

```json
"engines": { "cage": ">=0.2.5" },
"contributes": {
  "mcpServers": [{ "id": "main", "command": ["python3", "server.py"] }],
  "platform": {
    "secrets": { "hosts": ["api.example.com", "*.example.net"], "release": false },
    "egress": true
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `secrets.hosts` | 1–64 个域名规则：`api.example.com` 只匹配这个名字；`*.example.net` 只匹配它下面**一级**的名字（`a.example.net`，不含 `a.b.example.net`）；`**.example.net` 匹配下面任意级；两种通配都不含 `example.net` 本身。可以加 `:端口`，不写端口只匹配 443。不能是 IP 地址、`localhost` 或 `.local`、`.internal` 等本地名称；公共后缀（公共后缀列表里的条目，例如 `co.uk`、`github.io`、`workers.dev`、`googleapis.com`）本身和以它为基础的通配都不允许，请写出下面的具体域名。这是插件任何密钥能发往的上限，审查时可见 |
| `secrets.release` | 可选，默认 `false`。为 `true` 时插件可以申请拿到密钥本身（每个密钥由你确认一次） |
| `egress` | 可选，默认 `false`。允许插件列出节点、把凭据绑定到节点、在凭据专属的网络命名空间里运行程序 |
| `oauth` | 可选，最多 8 个登录方式（需要同时声明 `secrets`），见下文「订阅登录」 |

主机插件和环境内插件都可以声明；转接本机 MCP 的插件不能。升级时 `platform` 有任何变化，都和权限变化一样处理：「始终允许」被撤销，开发模式不会自动安装，回到待审核。声明 `platform` 不等于声明 `network` 权限，插件工具的确认规则不变。

#### 连接方式

声明了 `platform` 的插件每次启动时多拿到几个环境变量（和设置一样经 SSH 标准输入写入，不出现在命令行里）：

| 变量 | 主机插件 | 环境内插件 |
| --- | --- | --- |
| `PLUGIN_PLATFORM_TOKEN` | 64 位十六进制令牌 | 同左 |
| `PLUGIN_PLATFORM_URL` | `http://127.0.0.1:<端口>` | `http://platform.invalid`（占位，用下面的套接字连接） |
| `PLUGIN_PLATFORM_SOCKET` | 无 | 环境里的 Unix 套接字路径 |

环境内插件的套接字由插件自己那条 SSH 会话反向转发到电脑上的接口，程序启动时出现、退出时失效。每个请求带 `Authorization: Bearer $PLUGIN_PLATFORM_TOKEN`；Cage 只凭令牌认出是哪个插件，所以插件只能看到和使用自己的凭据。令牌每次启动都换新，旧令牌立即失效。没有这些变量时，说明 Cage 不支持或清单没有声明，插件应改用自己的存储（独立运行）。

```sh
curl --unix-socket "$PLUGIN_PLATFORM_SOCKET" -H "Authorization: Bearer $PLUGIN_PLATFORM_TOKEN" http://platform.invalid/v1/capabilities
```

`GET /v1/capabilities` 返回 `{"api":1,"plugin","kind","features":[...],"limits":{...}}`。`features` 只列出这台 Cage 支持且清单声明了的：`secrets`、`inject`、`release`、`oauth`、`extra_hosts`、`nodes`、`egress`、`browser`、`netns`、`events`。声明了 `secrets` 就有 `oauth` 和 `extra_hosts`。`netns` 只在能建立网络命名空间的本地环境里出现。

**安全边界**：环境里 Claude 和插件以同一用户运行，插件能调用的接口 Claude 也可能调用。所以接口本身的设计保证：密钥只能经 Cage 发往你同意过的网站，回来的内容里出现的密钥值被替换；添加或更换密钥必须由你在 Cage 的窗口里输入；交出密钥和首次使用某个节点都要你确认。电脑上的外部 Agent 入口可以查看「密钥」页，但不能做任何修改（回答请求、密钥、节点、许可都不行）。环境里以同一用户运行的任何程序都能用 `run` 在某个凭据的专属网络里运行程序：路由 id 是公开的哈希，环境用户本来就有免密码 sudo，这不带来新的权限；专属网络管的是流量走哪条路，不是环境内的访问控制。

凭据的浏览器标签与 Claude 账号的授权标签受同样保护：不能读写 Cookie，只显示来源和固定标题「插件授权」。外部 Agent 入口（`cage agent`）拿不到浏览器事件流；从 Cage 开始打开登录标签起，到最后一个登录标签关闭后几秒为止，它在标签列表里只看到占位（没有下载），浏览器的其他一切都用不了：任何浏览器操作（包括新开标签）、发往浏览器的输入和文件、下载、浏览器自己的页面和扩展，以及浏览器和 Claude Desktop 的屏幕（VNC 密码和画面）、共享剪贴板、浏览器声音和剪贴板文件。原因是登录标签里复制或选中的内容在浏览器显示的剪贴板里，Agent 自己的网页只要收到一次粘贴就能读到。发往桌面或终端的输入不受影响（指名登录标签的除外；字段名按处理程序的方式不分大小写读取，字段重复的请求直接拒绝）。在此之前已打开的屏幕、剪贴板、声音和下载连接，在 Cage 打开登录标签之前就会断开（你在浏览器里自己打开的，最迟在下一次检查时断开）；读不到标签时先重试几次，仍读不到才拒绝或断开。Cage 浏览器在环境里有自己的显示（:77），发往桌面的输入（Claude Desktop 的 :78）和终端的输入到不了它。

**登录标签里复制的内容只留在浏览器里**：登录标签开着（或正在打开）时，在浏览器显示（:77）里复制的内容不会共享到 Claude Desktop、其他桌面或你的电脑，浏览器页面的复制按钮也不会把登录标签里的内容交给工作台；从电脑或 Claude Desktop 复制进浏览器照常可用。这时浏览器里的其他网页也不能读取剪贴板。最后一个登录标签关闭后，浏览器的剪贴板立即换回共享剪贴板的内容，选中的文字也被清空，登录时复制或选中的东西不会留下来；关闭后的几秒内，浏览器里复制的内容仍不共享（复制时正开着登录标签的读取，无论多久读完都不共享）。登录标签的浏览器资料不接受下载，页面发来的文件不会进入环境的下载目录。凭据的浏览器资料（`/home/cage-browser/PluginProfiles`）和账号授权浏览器一样，环境用户凭免密码 sudo 可以读到，请把它当作环境可见的登录会话。「密钥」页的任何修改都只接受 Cage 本机窗口或经 SSH 认证的桌面客户端（与主机工具相同的受信任窗口检查），其他浏览器和已配对的手机不能修改。

**边界**：上面这些限制针对 `cage agent` 接口。能在你的电脑上执行任意命令的程序不受它们约束：它可以用 `cage shell` 以免密码 sudo 进入环境，读取凭据的浏览器资料和浏览器显示；它也可以直接连接本机转发的浏览器画面端口（127.0.0.1:15900），使用此前取得的 VNC 密码。请只让你信任的程序在电脑上运行。

环境内插件的套接字名为 `/tmp/.plugin-platform-<目录名>.<随机>.sock`；目录名里不会有点，所以清理旧套接字时不会删到别的插件的。

#### 接口

接口都在 `/v1` 下，请求和响应是 JSON。路径里的 `{id}` 是插件自己的凭据 id（小写字母、数字、`.`、`_`、`-`，最多 64 个字符），响应里的 `handle` 是完整句柄。

| 方法与路径 | 需要 | 做什么 |
| --- | --- | --- |
| `GET /v1/capabilities` | — | 能力检测 |
| `GET /v1/nodes` | `nodes` | 节点列表：`{"nodes":[{"id","name","region","online","environment"}]}`。只有名称、出口地区（国家代码，未知时为空）、是否在线、是否为环境当前所用；没有地址和凭据。加 `?check=1` 先逐个检查一次 |
| `GET /v1/credentials`、`GET /v1/credentials/{id}` | `secrets` 或 `egress` | 插件自己的凭据：`handle`、`id`、`label`、`kind`（`secret` 或 `network`）、`masked`（末 4 位）、`hosts`、`inject`、`node`、`node_state`（`environment`、`approved`、`revoked`）、`released`、`created`、`rotated` |
| `PUT /v1/credentials/{id}` | `egress` | 建立或改名一个**仅网络**凭据：`{"label"}`。用于登录信息在环境里的账号（例如订阅制命令行工具），只为了给它绑定节点 |
| `DELETE /v1/credentials/{id}` | `secrets` 或 `egress` | 插件删除自己的凭据和值 |
| `POST /v1/secrets/request` | `secrets` | 请 Cage 打开「添加密钥」窗口，见下 |
| `PUT /v1/credentials/{id}/node` | `egress` | 绑定节点：`{"node":"<节点 id>"}`，`""` 为跟随环境出口 |
| `POST /v1/http` | `inject` | 代发请求：Cage 在电脑上填入密钥后发出，流式返回，见下 |
| `POST /v1/secrets/{id}/release` | `release` | 拿到密钥本身：`{"handle","value"}` |
| `POST /v1/oauth/login` | `oauth` | 由 Cage 完成订阅登录，见「订阅登录」 |
| `POST /v1/credentials/{id}/browser` | `browser` | 在凭据自己的环境内浏览器里打开网址（官方命令行工具的登录），见「凭据的浏览器」 |
| `POST /v1/credentials/{id}/netns` | `netns` | 准备凭据的专属网络，返回运行程序用的命令前缀，见下 |
| `GET /v1/events` | `events` | Server-Sent Events，见下 |

**添加与更换密钥**：`POST /v1/secrets/request`，请求体

```json
{ "id": "key-1", "label": "示例服务 1", "hint": "在控制台的 API Keys 页面复制",
  "hosts": ["api.example.com"], "inject": { "type": "header", "name": "Authorization", "prefix": "Bearer " }, "node": "" }
```

- 调用会阻塞，直到你在工作台里保存或取消，最多 10 分钟；工作台不在前台时会发系统通知。插件只拿到 `{"handle","created"}`。
- `id` 省略时由名称生成；`id` 已是密钥时是「更换」窗口：只换值，`hosts`、`inject`、`node` 不能改（省略或与原来相同）。更换会收回已有的交出许可。
- `hosts` 最多 16 个，规则同上。不在清单 `secrets.hosts` 范围内的是「额外网站」：窗口里逐个列出、标明「不在插件声明范围内」，你必须逐个勾选，否则无法保存；额外网站不能用 `**.` 通配。见下文「额外网站」。
- `inject` 决定密钥填在哪里，添加后固定，插件每次请求不能另选：`header`（`name`，可选 `prefix`，最多 32 个可见字符；不能是 `Host`、`Content-Length`、`Transfer-Encoding`、`Connection`、`Upgrade`、`TE`、`Trailer`、`Keep-Alive`、`Expect` 和 `Proxy-*`）、`query`（`name`，同名参数被替换，其他参数顺序不变）、`json`（`field`，请求体必须是 JSON 对象，最多 16 MiB）。
- `node` 可选；插件还没用过这个节点时，在同一个窗口里一并确认。
- 窗口里你可以改名称，可发往的网站和填入方式只能接受或取消。同一个插件同一时间只开一个窗口（否则返回 `busy`）。

**代发请求（流式）**：`POST /v1/http`。请求头 `X-Plugin-Request` 是下面 JSON 的 base64url 编码（可不带填充）；请求体就是要发给服务商的内容，按原样流式转发，`header`、`query` 方式没有大小上限。

```json
{ "credential": "key-1", "method": "POST", "url": "https://api.example.com/v1/chat", "headers": { "Content-Type": "application/json", "Accept": "text/event-stream" }, "timeout": 600 }
```

- 只发 `https`，主机名和端口要同时符合这个密钥的 `hosts` 和清单当前的 `secrets.hosts`；IP 地址、本地名称、带用户名的地址一律拒绝。方法只能是 GET、HEAD、POST、PUT、PATCH、DELETE、OPTIONS。`timeout` 以秒计，1–3600，默认 300，含流式读取的全部时间。
- 经凭据绑定的节点（或环境出口）发出，域名也经同一条路解析。**节点不可用时直接失败（`node_offline`），绝不改走环境出口。**
- 插件给的 `Accept-Encoding`、`Range`、`If-Range` 不会转发：回应要完整、以明文检查是否含有密钥。压缩由 Cage 自己请求并在检查前解压；仍是压缩编码的回应（例如服务商主动返回的 `br`）不会交给插件，而是返回 `upstream_unreachable`。
- 服务商的回应原样流回：状态码、响应头（去掉逐跳头和 `Set-Cookie`）、正文逐块转发，SSE 不会被攒批；带 `X-Plugin-Upstream: 1`。平台自己的错误不带它，而是带 `X-Plugin-Error: <错误码>` 和 JSON 错误体。不跟随重定向，3xx 原样返回。
- 回应里出现的密钥值（请求头和正文）都被替换为 `[secret:<句柄>]`，不论它怎样写：检查时边读边解码，百分号编码（大小写均可，空格写成 `+` 或 `%20`）、JSON 的 `\uXXXX`（大小写均可，含代理对）、`\/` 及其他转义，混用也能认出。订阅令牌刷新重试后，旧令牌和新令牌都会被替换。`Content-Encoding` 只要有一个值不是 `identity` 就拒绝转发。
- 插件断开连接时，对服务商的请求一并取消。同一插件最多同时 16 个代发请求。

**交出密钥**：只有在命令行工具等必须拿到值本身时才用。每个密钥第一次交出时由你确认，确认窗口写明交出后在环境里可见；之后直到更换或你收回许可都不再询问。「密钥」页给交出过的密钥标上「环境内可见」。已经交出的值无法收回，请到服务商处作废。主机插件同样需要确认。凭据会记住当前的值「曾交出」（收回交出许可后仍然记住）；你在「密钥」页更换或撤销它、或插件请求更换或重新登录时，确认窗口都会提醒旧值曾经交给哪个插件（环境内插件时在环境内可见），在服务商处作废之前仍然有效。插件在添加密钥或登录时可以附上可选的 `console_url`（https 公开域名，不带用户名或密码），这时会有一个按钮在这台电脑的浏览器里打开服务商控制台，按钮上写明网站。换成新值后提醒清除；订阅令牌的自动刷新不算更换。从未交出过的凭据不会提醒。

**订阅登录**：订阅制服务的令牌同样不进入环境。插件在清单里把 OAuth 登录方式写成数据：

```json
"oauth": [{ "id": "vendor", "title": "示例服务", "authorizeUrl": "https://auth.example.com/oauth/authorize", "tokenUrl": "https://auth.example.com/oauth/token",
  "clientId": "app_123", "scopes": ["openid", "offline_access"], "redirect": { "host": "localhost", "port": 1455, "path": "/auth/callback" },
  "authorizeParams": { "prompt": "login" }, "tokenFormat": "form" }]
```

| 字段 | 说明 |
| --- | --- |
| `authorizeUrl`、`tokenUrl` | 登录页与令牌地址，必须是 https 的公开域名 |
| `clientId`、`clientSecret` | 客户端编号；`clientSecret` 只给自带公开密钥的桌面客户端用 |
| `scopes` | 最多 32 个 |
| `pkce` | 默认使用 PKCE（S256），写 `false` 才关闭 |
| `redirect` | 回到电脑的地址：`host` 为 `localhost` 或 `127.0.0.1`，`port` 为 0（任意空闲端口）或服务商登记的 1024–65535 端口，`path` 以 `/` 开头 |
| `authorizeParams` | 登录页的额外参数，最多 8 个，不能覆盖 `response_type`、`client_id`、`redirect_uri`、`state`、`code_challenge`、`code_challenge_method`、`scope` |
| `tokenFormat` | 令牌请求的格式：`form`（默认）或 `json` |

登录方式也可以不写进清单，而是随请求带上：`"inline_recipe": {…}`，字段和检查规则与 `platform.oauth` 完全相同，`id` 不能与清单里的重名。这时窗口把登录页和令牌地址的网站标为「不在插件声明范围内」、逐个勾选，并显示客户端编号；按插件和配方的哈希记住，配方变了会重新当作首次登录。刷新令牌时用凭据里保存的这份配方；重新登录时只给 `{"id","recipe"}` 即沿用它。

`POST /v1/oauth/login`，请求体 `{"recipe","inline_recipe"?,"id"?,"label"?,"hosts":[...],"inject"?,"node"?}`：Cage 先在自己的窗口里列出登录服务的网站（首次登录这个方式时特别标出）、令牌可发往的网站和出口节点，你允许后在**环境内的 Cage 浏览器**里、用这个凭据**单独的资料**（Cookie 与存储互不共享，同一服务商的两个账号不会串号）打开登录页；凭据绑定了节点时，这个浏览器资料经该凭据的专属网络联网（与绑定节点的 Claude 账号授权同一套机制），登录页的出口就是节点；跟随环境出口的凭据则走环境出口。所有登录都必须使用 PKCE（S256），配方写 `"pkce": false` 会被拒绝，因为授权码会经过环境内的浏览器和监听程序。每个凭据的浏览器资料带一个随凭据生成的随机盐：同一 id 重新建立、或改绑到另一个节点或环境出口时都换成全新的资料，旧会话不会经别的出口重放；撤销凭据或卸载插件时，进行中的登录和打开页面立即结束。回调由环境里的监听程序在配方的回环端口接收（绑定节点时在同一个专属网络里），只接受回调路径和匹配的 `state`，收到一次即关闭，把 `code` 和 `state` 交回电脑；电脑再校验 `state`，并再次确认节点许可（登录期间被你收回就以 `node_not_approved` 失败，保存令牌时也不会恢复许可），再用只在电脑上的 PKCE 校验码经凭据的出口换取令牌，校验码和令牌都不进入环境。电脑放弃等待时关闭监听程序的标准输入，它立即退出。访问令牌和刷新令牌都存进密钥库，插件只拿到 `{"handle","created"}`。`inject` 默认是 `Authorization: Bearer`。之后用 `POST /v1/http` 和普通密钥一样发请求，可发往的网站和节点规则完全相同。访问令牌快到期，或服务商回答 401 时，Cage 在电脑上用刷新令牌换新令牌并重发一次（请求体不超过 16 MiB 时）；刷新失败返回 `relogin_required`，凭据标为「需要重新登录」，并发出 `credential` 事件 `relogin_required`，插件用同一个 `id` 再调用一次登录即可。刷新令牌永远不离开电脑；`release` 只交出访问令牌。环境不能建立专属网络时（例如远程主机），绑定节点的凭据无法登录（`not_supported`），绝不改用电脑上的浏览器；跟随环境出口的凭据照常可以登录。撤销凭据或卸载插件时，它的浏览器资料一并删除。

**额外网站**：插件不必为了新的服务商发新版本。添加密钥或订阅登录时可以请求清单范围以外的网站，由你在 Cage 的窗口里逐个勾选同意；同意的网站按凭据保存（凭据里的 `extra_hosts`）。使用时目标必须符合凭据的网站，并且在清单范围内或是你同意过的额外网站。「密钥」页同样标出这些网站，可以单独撤销某一个（凭据只剩这一个网站时请撤销整个凭据）；撤销后插件收到 `credential` 事件 `host_withdrawn`。同意和撤销都记入使用记录（`extra_host_approved`、`extra_host_withdrawn`），插件详情页显示「用户额外允许的网站」的数量。外部 Agent 入口不能同意或撤销。更换密钥和重新登录沿用已保存的网站，不会新增额外网站。

**凭据的浏览器**：官方命令行工具自己发起登录时，用 `POST /v1/credentials/{id}/browser`（`{"url"}`，需要 `browser` 能力，即声明 `egress`）在这个凭据的环境内浏览器资料里打开登录页，资料、专属网络和规则都与上面相同；同一专属网络里运行的命令行工具可以直接收到浏览器发往 `http://localhost:<端口>` 的回调。插件可以把命令行工具的 `BROWSER` 指向一个调用这个接口的小程序。可打开的地址：`https://` 公开域名，主机须在插件声明的范围内（`secrets.hosts` 或页面的 `openUrls`），否则由你在 Cage 的窗口里勾选「不在插件声明范围内」的网站后才打开，按插件和网站记住，可在「密钥」页撤销；以及带端口的 `http://localhost` 或 `http://127.0.0.1` 页面，**仅限绑定了节点的凭据**（只在它的专属网络里解析）；跟随环境出口的凭据打开这类地址会被拒绝（`url_not_allowed`），因为它们会是环境自己的服务。同意的网站按主机和端口记住。已知差距：只在打开页面时检查，页面之后在同一标签里跳转到别处不再检查。

**专属网络**：`POST /v1/credentials/{id}/netns`（请求体 `{}`）返回

```json
{ "mode": "node", "node": "<节点 id>", "exec": ["/usr/local/lib/plugin-routes/run", "<路由 id>", "--"] }
```

把 `exec` 接在要运行的命令前面，例如 `subprocess.Popen(r["exec"] + ["tool", "login"])`。程序保留调用者的用户、环境变量、当前目录和标准输入输出，只是所有 TCP 连接和域名解析都经这个节点；其他 UDP 不通，IPv6 关闭，系统解析服务的套接字被屏蔽。命名空间没有通往环境出口的路，节点离线时连接失败，不会回落。凭据跟随环境出口时返回 `{"mode":"environment","exec":[]}`，直接运行即可。改绑节点后（收到 `rebound` 事件）请重新获取。同一插件同一时间只准备一个专属网络（否则返回 `busy`）；某个节点准备失败后 30 秒内直接返回 `node_offline`，不再尝试，以免拖慢 Claude 账号的专属网络。命名空间沿用 Claude 账号专属出口的同一套机制，以凭据自己的 id 建立，互不影响。

**事件**：`GET /v1/events`（`Accept: text/event-stream`），每 15 秒一行 `: keep-alive`。

```
event: node
data: {"node":"<节点 id>","online":false}

event: credential
data: {"handle":"main/key-1","change":"revoked"}

event: lock
data: {"locked":true}
```

`change` 取值：`revoked`、`rotated`、`rebound`、`released`、`unreleased`、`approval_revoked`、`relogin_required`、`host_withdrawn`。有事件流打开时，Cage 每 30 秒检查一次插件凭据绑定的节点；收到 `online: false` 时插件应改用下一个账号，Cage 自己不会改道。

#### 错误码

错误体为 `{"error":{"code","message"}}`，`message` 是给用户看的说明，请按 `code` 判断：

| `code` | HTTP | 含义 |
| --- | --- | --- |
| `unauthorized` | 401 | 令牌缺失或失效（插件已重启） |
| `not_supported` | 404 | 这台 Cage 没有这项能力，或清单没有声明 |
| `bad_request` | 400 | 请求格式不对 |
| `not_found` | 404 | 没有这个凭据（可能已被你撤销） |
| `conflict` | 409 | id 已被另一种凭据占用 |
| `host_not_allowed` | 403 | 目标不在这个凭据允许的网站里（不在它的网站中，或既不在清单范围内也不是你同意过的额外网站）；或额外网站没有勾选、用了 `**.` |
| `url_not_allowed` | 403 | 不是 https、带用户名、IP 地址或本地名称 |
| `node_not_found` | 404 | 没有这个节点 |
| `node_not_approved` | 403 | 你拒绝或收回了这个插件使用这个节点 |
| `node_offline` | 503 | 节点不可用，没有回落到环境出口 |
| `egress_closed` | 503 | 环境出口本身关闭（环境未运行或网络检测未通过） |
| `vault_locked` | 423 | Cage 已锁定，读不到密钥 |
| `user_cancelled` | 409 | 你关闭了添加密钥的窗口 |
| `user_denied` | 403 | 你拒绝交出密钥 |
| `approval_timeout` | 408 | 没有在时限内回答 |
| `busy` | 429 | 同时请求过多，或已有一个添加密钥的窗口 |
| `too_large` | 413 | 请求过大 |
| `upstream_unreachable` | 502 | 节点或出口正常，但连不上目标 |
| `upstream_timeout` | 504 | 超过 `timeout` |
| `netns_failed` | 500 | 专属网络建立失败 |
| `relogin_required` | 403 | 订阅登录已失效且刷新失败，需要重新登录 |
| `internal` | 500 | 其他错误 |

#### 你看到的：「密钥」页

设置里的「密钥」列出每个凭据：所属插件、名称、种类（密钥、仅网络、设置项）、密钥末 4 位、可发往的网站与填入方式、出口节点和是否在线、是否「环境内可见」。可以添加、更换、撤销、改出口、收回交出许可；还列出每个插件可以使用的节点（可收回，收回后绑定到它的凭据立即被切断）和最近 500 条使用记录（时间、插件、句柄、动作、目标网站、结果，不含密钥、路径、查询串或内容）。

密钥值保存在 `plugin-vault.json`（随 Cage 账户加密，Windows 上再用 DPAPI 绑定到当前用户），只在 Cage 解锁时可读；其余信息在 `plugin-credentials.json`，使用记录在 `plugin-vault-usage.jsonl`。卸载插件时它的凭据、节点许可和值一并删除。插件返回给 Claude 或页面的任何内容中，8 个字符以上的密钥值（包括设置里的密钥、订阅登录的刷新令牌，以及它们的百分号编码和 JSON 转义形式）都会被替换为 `[secret:<句柄>]`。以 base64 等方式编码的二进制内容不在检查范围内。卸载插件时，它所有凭据的专属网络立即断开，还没回答的窗口一并关闭，之后不会再为它保存任何密钥。

### 工具的命名和说明

工具的名称、标题和说明，以及参数和结果的名称与说明，都会发送给模型，所以只描述工具做什么。其中出现本产品的名字，或者「虚拟机」「客机」「VM」「guest」之类描述运行环境的词，插件会被拒绝加载。只给页面的工具也一样检查。工具返回的结果和错误信息同样会交给模型，请遵守同样的要求。

命中时，报错写明工具（或提示词）、字段的路径（如 `inputSchema.properties.path.description`）和命中的词，并给出改写建议：产品名直接删掉，只写工具做什么；描述运行环境的词改成 “workspace”，或者干脆不写运行位置。一个工具或提示词命中，整个插件都会被拒绝。

工具名不能与已有工具重复。`run_command` 和 `command_job` 由内置的命令插件使用，`search_files`、`find_files` 和 `search_excludes` 由项目搜索使用（见下文「项目搜索与搜索提供者」）。两个插件的工具重名时，按插件目录名排序在前的那个正常加载，另一个加载失败。

### 项目搜索与搜索提供者

在共享项目里递归搜索（`grep -r`、`rg`、`find` 等）要经过共享目录逐个读文件，冷缓存时很慢。Cage 因此把项目搜索做成一个固定的**搜索提供者角色**，Claude 只看到这个角色的三个工具（在 `computer` 服务下）：

| 工具 | 做什么 |
| --- | --- |
| `search_files` | 按内容搜索：正则或固定字符串、是否区分大小写、上下文行数、只搜某些 glob、输出匹配行 / 文件列表 / 每个文件的匹配数、条数上限、本次临时排除规则 |
| `find_files` | 按文件名或路径 glob 找文件（`**/*.cs` 任意层级，`*.json` 只在顶层） |
| `search_excludes` | 查看、添加、删除排除规则 |

- **范围**：默认搜索所有文件，包括隐藏文件，二进制内容自动跳过；不读项目自带的 `.gitignore`、`.ignore`，只按 Cage 的排除规则跳过目录或文件。
- **排除规则**：写法和 `.gitignore` 一样。所有项目共用一组内置规则：`.git/`、`.svn/`、`node_modules/`、`Library/`、`Temp/`、`obj/`、`bin/`；Claude 添加的规则按项目保存在 Cage 配置目录的 `search-excludes.json`，绝不写进项目，换提供者也不会丢；每次调用还可以临时附加规则。规则只能缩小范围：以 `!` 开头的否定规则、绝对路径和含 `..` 的规则都会被拒绝。修改排除规则不需要确认。
- **固定的安全规则**（由内置插件保证，模型改不了）：只能搜已共享的项目文件夹；不跟随指向项目外的链接和 junction，指向另一个共享项目的照常搜（例如克隆工程链接回主工程的 `Assets`）；结果按电脑信息脱敏；内置插件只运行随 Cage 安装的 `rg`，参数固定，不联网，出网保护缺失时也能用；它在能力表里归为「读项目文件」，默认始终允许，不弹窗。
- **在哪里搜**：路径在共享项目里，就在电脑上用随包的 `rg` 搜；路径在环境内，就由环境里的中继程序用环境自带的 `/usr/bin/rg` 搜，不经过电脑。对 Claude 来说始终是同一组工具。
- **切换提供者**：在设置的「电脑操作确认 → 项目搜索」里选择，只能在这台电脑的 Cage 窗口中修改。

#### 第三方搜索提供者

第三方插件可以替代内置搜索：

- 清单写 `"roles": ["search"]`（需要 `kind` 为 `host`；较早的 Cage 不认识 `roles`，会拒绝整份清单，所以 `engines.cage` 要写成支持它的版本），并实现 `search_files` 和 `find_files` 两个工具，参数与上表相同。Cage 调用时 `path` 是电脑上的绝对路径，`exclude` 是合并好的完整规则列表（内置 + 项目 + 本次）。
- 结果用结构化内容返回，格式与内置相同：`search_files` 返回 `{matches: [{path, line, text, context?}], files: [...], counts: [{path, count}], truncated?, message?}` 中对应输出方式的一项，`find_files` 返回 `{files: [...], truncated?, message?}`，路径都是电脑上的绝对路径。
- 这两个工具只由 Cage 调用，不直接提供给 Claude，也不占用工具名。
- 第三方提供者照常经过插件审查，不会自动获得「读项目文件 = 始终允许」：每次调用都按插件的授权询问，用户可以在插件详情页对它设为始终允许。
- 上面的固定安全规则只有内置插件能保证。Cage 对第三方结果做能做的检查：解析每条结果的真实路径，不在共享项目里的条目丢弃，并在 `message` 里注明丢弃了几条；然后脱敏。

#### 客户端适配器规范

Cage 把「工具」「统一的状态」「每个客户端的适配器」分成三层：

1. **工具**：上面的搜索角色，挂在 `computer` 服务上，客户端通过环境里的中继程序（stdio）连接。
2. **统一的状态**：环境里的 `~/.local/share/mcp-relay/search.status.json` 记录角色是否可用、原因、工具名、共享项目根目录（环境里的写法）和内置排除规则，只认角色，不认具体插件；`computer.status.json` 记录到电脑的通道是否健康（超过 90 秒的记录不可信）。
3. **适配器**（`internal/workbench/host_tools_config.py` 里每个客户端一个类）负责两件事：
   - **注册**：把 `computer` 服务写进这个客户端的 MCP 配置；
   - **路由**：引导这个客户端只用搜索工具，用不了时回退。Claude Code（包括 Claude Desktop 里的 Code）的适配器在环境里写一份托管设置 drop-in（`/etc/claude-code/managed-settings.d/50-project-search.json`），装一个调用前钩子（PreToolUse）：拦下 Claude Code 自带的 Grep、Glob，以及 Bash 里的 `grep -r`、`rg`、`find`、`fd`、`ag`、`git grep`，提示改用搜索工具并写明工具名。
   - **回退规则**按路径判断，状态每次实时读取：共享项目路径在通道不通、搜索已停用、电脑上的 `rg` 缺失或所选提供者没有运行时放行；环境内路径在环境里的 `rg` 缺失时放行。只要一个目标路径用不了，整条调用放行。

> **硬性要求**：以后接入的 Antigravity、Codex 等应用插件或适配器，**必须**把搜索工具注册给对应客户端，并让这个客户端的搜索走搜索工具（按上面的回退规则），否则它读共享项目会非常慢。账号适配器插件用清单里的 `searchClient` 声明，见下文「账号适配器」；Cage 内置的客户端在 `host_tools_config.py` 的 `ADAPTERS` 里加一个类，实现 `register` 和 `route`。

适配器的第三件事是 **按项目注册**（`sync_projects`）：把转接本机 MCP 的插件（见上文）注册到这个客户端里只对某个项目生效的位置，并收回不再需要的条目。Claude Code 的适配器写 local scope；没有按项目配置的客户端（例如 Claude Desktop 的聊天）什么都不做。新客户端如果支持按项目配置 MCP 服务器，就实现这个方法；不支持时，转接插件在这个客户端里不可用。

### 账号适配器（多账号应用插件）

Claude 的多账号功能（多个账号并排登录、编号、命令名、额度、自动分配、额度用完时接续）也可以给别的应用用，比如 Codex、Antigravity。Claude 是内置的第一个；其他应用由**账号适配器**插件接入。

**谁做什么**：
- **Cage**：给每个账号建一个独立的 HOME（`~/.local/share/cage/apps/<app>/accounts/<id>/home`，登录、密钥环和数据都在里面），打开或停止每个账号的窗口和终端，按清单把共用路径链接到真实 HOME，挑账号、记编号和命令名，并且只在额度读数确认用完时接续到下一个账号。
- **应用自己的默认实例**：照旧用真实 HOME，Cage 不改它。
- **插件**：只负责"看"，即读出谁登录了、额度还剩多少。它不启动应用、不登录、不改应用的数据。

**清单**：`kind` 为 `guest`，`roles` 写 `["accounts"]`，只有一个带 `command` 的 MCP 服务，`engines.cage` 至少 `0.2.2`。`contributes.accounts[]` 每个应用一项，最多 4 项：

```json
"roles": ["accounts"],
"contributes": {
  "mcpServers": [{ "id": "adapter", "command": ["python3", "server.py"] }],
  "accounts": [{
    "app": "antigravity",
    "title": "Antigravity",
    "desktopApp": "antigravity-app/antigravity",
    "login": { "kind": "desktop" },
    "home": {
      "shared": [{ "path": "~/.gemini/GEMINI.md", "kind": "file" }],
      "passthrough": []
    },
    "quota": { "kinds": ["model"] },
    "searchClient": {
      "mcpConfig": { "format": "json", "file": "~/.gemini/config/mcp_config.json", "fallbackFiles": ["~/.gemini/antigravity/mcp_config.json"], "key": ["mcpServers"] },
      "route": { "instructions": "~/.gemini/GEMINI.md" }
    }
  }]
}
```

| 字段 | 必需 | 说明 |
| --- | --- | --- |
| `app` | 是 | 这个应用的账号标识：小写字母、数字和连字符，所有已安装插件中唯一 |
| `title` | 是 | 界面上显示的应用名，不超过 80 个字符 |
| `command` | 否 | 终端里选账号用的命令词，写法 `cage <command> <账号名>`，省略时用 `app`。Cage 自己的命令词（`account`、`login`、`claude` 等）会被拒绝。有同名的 Claude 账号时 Claude 账号优先，这时用 `cage --app <command> <账号名>` |
| `desktopApp` | 否 | 每个账号打开的桌面应用：本插件 `desktopApps` 里的 `id`，或者写成 `<插件名>/<id>`，引用另一个插件带来的应用。被引用的插件卸载后，账号显示"应用未安装"，数据保留 |
| `cli` | 否 | 应用的终端程序：`{"command": ["codex"]}`。程序写名字（按 `PATH` 查找），或写 `/usr`、`/opt` 下的绝对路径。`desktopApp` 和 `cli` 至少有一个 |
| `login` | 是 | 新账号怎么登录：`{"kind": "desktop"}`，在这个账号自己的窗口里登录，需要 `desktopApp`；或 `{"kind": "cli", "command": ["codex", "login"]}`，在用这个账号 HOME 的终端里运行登录命令 |
| `home.shared` | 否 | 所有账号和默认实例共用一份的路径（全局指令、扩展等），`kind` 为 `file` 或 `dir`。共用的那一份就是默认实例在真实 HOME 里的那份 |
| `home.passthrough` | 否 | 用户自己的文件，原样链接进每个账号的 HOME。`~/.gitconfig`、`~/.config/git`、`~/.ssh` 总是链接 |
| `launch` | 否 | 账号启动时附加的 `args` 和 `env`，唯一可用的变量是 `${ACCOUNT_HOME}`。`HOME`、`XDG_*`、`CAGE_*`、`LD_*` 由 Cage 设置，不能写 |
| `quota.kinds` | 否 | 额度读数的种类：`window`（如 5 小时窗口）、`model`（按模型的额度）。应用没有额度就省略 |
| `extensions` | 否 | 可选功能：`handoff`（把对话交接到另一个账号）、`token_stats`（每日 Token 统计） |
| `searchClient` | 是 | 让这个应用使用项目搜索工具，见下 |

路径一律写成 `~/...`，不能含 `..`，彼此不能重叠。密钥环（`~/.local/share/keyrings`）、Cage 和 Claude 自己的目录（`~/.local/share/cage`、`~/.claude`、`~/.config/Claude` 等），以及包含它们的上级目录（如 `~/.config`），都不能共用或链接。

**角色工具**：这些工具只由 Cage 调用，不提供给 Claude，也不给插件页面。每次调用都带一个 `account` 参数：`{"id", "home", "default"}`。`home` 是这个账号在环境里的 HOME；`default` 为 true 表示应用的默认实例，这时 `home` 是真实 HOME。插件只读 `home` 下的应用文件。

| 工具 | 必需 | 返回 |
| --- | --- | --- |
| `account_identity` | 是 | `{logged_in, email, organization, plan, display}`。`email` 必须是普通的邮箱地址 |
| `account_quota` | 是 | `{status, scope, windows: [{key, label, kind, remaining_percent, resets_at, observed_at}]}`。`status` 是 `reported`、`partial`、`unavailable`、`not_applicable`、`error` 之一，不认识的值按 `error` 处理。`remaining_percent` 为 0–100 的剩余百分比；时间都是 Unix 秒，`resets_at` 未知时写 0，`observed_at` 不能晚于当前时间。`scope` 是正在用的模型，可以为空 |
| `account_events` | 否 | `{events: [{kind, model, at}]}`：应用最近报告的失败。`kind` 是 `quota`、`overloaded`、`auth`、`unknown` 之一，只有 `quota` 可能触发接续 |
| `account_handoff_prepare`、`account_handoff_apply` | 声明了 `handoff` 时 | 交接对话 |
| `account_token_stats` | 声明了 `token_stats` 时 | `{days: [...]}`，格式和 Claude 的 Token 统计相同 |

清单声明了 `tools` 时必须包含必需的工具和所声明功能的工具，否则清单校验不通过。没声明时，`cage-plugin` 校验草稿时会启动一次服务确认；插件运行后缺少必需工具的，账号面板里这个应用显示原因，不会去调用。

**自动接续**：和 Claude 一样，只有确认额度用完才切换。
- 适配器实现了 `account_events` 的，必须收到 `quota` 事件；没实现的，必须是一次新拉取的读数，并且当前模型（或时间窗口）的剩余为 0。
- 然后按 Claude 的规则再确认一次：重置时间在未来且已用完，或者重置时间未知、但读数在 15 分钟以内。
- 会话策略要允许，源账号要有接续分组，并且同组里有启用、已登录、仍有额度的账号。
- 旧读数、服务过载、登录失效、未知错误都不会触发切换。

**客户端声明**：Cage 怎样知道一个 AI 应用的 MCP 配置和全局指令文件在哪。它有三个来源，格式相同（下表的 `mcpConfig` 和 `route`）：

- Cage 内置：目前是 Codex（`~/.codex/config.toml` 的 `mcp_servers`，指令 `~/.codex/AGENTS.md`）和 Antigravity（`~/.gemini/config/mcp_config.json`，旧版位置 `~/.gemini/antigravity/mcp_config.json`，指令 `~/.gemini/GEMINI.md`）。不需要装账号插件。
- 任何插件的 `contributes.clients`（需要 `engines.cage` 至少为 `0.2.9`，最多 4 项）：`[{"app": "<应用标识>", "desktopApp": "<本插件的 desktopApps id，或 插件名/id>", "mcpConfig": {...}, "route": {...}}]`。以后接入新的 AI 工具，加一份这样的声明即可，不用改 Cage。
- 账号插件的 `searchClient`（见下）。

写入条件：账号插件声明的应用，每个 HOME 都写。其他声明在一个 HOME 里满足任一条件才写：`desktopApp` 对应的桌面应用已经由 Cage 装好（在应用第一次启动前就写好），或者这个 HOME 里已经有应用的配置文件夹（`file` 或 `fallbackFiles` 所在的文件夹，适用于用其他方式装的应用）。没装的应用不会多出文件。

同一个应用有多份声明时：插件的声明整份替换 Cage 内置的，不逐项合并；两个插件声明了同一个应用时，按插件名排序取第一个，日志里记一条警告。

每次刷新工具注册时补写了哪个文件、为什么（文件不存在、为空、缺 `computer` 这一项、Cage 自己的旧条目过时），都会记进诊断日志；新版本第一次注册时还会记下覆盖了哪些客户端。

**`searchClient`（硬性要求）**：没有它，插件校验不通过。它是声明，不是代码：注册和路由的文件由 Cage 自己的程序写，插件的代码不会进入这个程序。
- 写入位置：每个账号的 HOME 和真实 HOME 各写一份。
- 写入规则：只增删 Cage 自己写的条目，写之前备份（每个文件留最近 5 份，在环境里的 `~/.local/share/mcp-relay/client-backups/`），不覆盖用户自己写的同名条目。链接到真实 HOME 的共用文件写在真实那份上，不会被换成副本；指向两个 HOME 以外的链接不动。
- 写入时机：每次刷新工具注册时（启动、插件变化、每分钟的检查）；新账号的目录准备好后，在应用启动前立即写一次。插件卸载后，它写过的条目在下一次刷新时收回，`disableTools` 改过的值恢复成原来的值（用户之后自己改过的不动）。

| 字段 | 说明 |
| --- | --- |
| `mcpConfig` | 应用的 MCP 服务配置文件。JSON：`{"format": "json", "file": "~/...", "key": ["mcpServers"]}`，`key` 是服务对象所在的路径。TOML：`{"format": "toml", "file": "~/.codex/config.toml", "table": "mcp_servers"}`。Cage 在这里加上 `computer` 服务 |
| `mcpConfig.fallbackFiles` | 可选，最多 3 个：应用换过位置的同一个配置文件，在 `file` 之后按从新到旧写。每个 HOME 里，Cage 写 `file` 和这些路径中第一个所在文件夹存在的那个；都不存在时写 `file`。用于应用新旧版本读不同位置的情况，例如 Antigravity 新版把 `~/.gemini/antigravity/mcp_config.json` 搬到了 `~/.gemini/config/mcp_config.json`，之后只读新位置。收回时这些位置都会检查。需要 `engines.cage` 至少为 `0.2.9`：更早的应用不认识这个字段，会拒绝整份清单 |
| `route.instructions` | 应用的全局指令文件。Cage 在里面维护一段托管的提示，写明搜索工具的名字，以及按上面的回退规则什么时候可以用应用自带的搜索 |
| `route.disableTools` | 可选：应用配置里能关掉自带搜索工具的一项，写法 `{"format", "file", "key", "value"}`，TOML 的 `key` 先写表名再写键名。只有支持这种设置的应用才写 |

> **已知差距**：只有 Claude Code 有调用前钩子，能强制拦下自带搜索。其他应用只能靠指令块，加上关掉自带工具（如果它的配置支持）。

用 `cage-plugin` 起草时，脚手架模板 `accounts-adapter` 会生成清单和一个最小的适配器服务；`plugin_get_guide` 的 `accounts` 一节是给 Claude 看的同一份规则。

### 提示词与斜杠指令（MCP Prompts）

所有已启用插件的 MCP 能力统一通过名为 `computer` 的 MCP 服务接入环境内的 Claude Code、默认 Claude Desktop 以及多账号编号 Desktop 实例。转接本机 MCP 的插件例外：它们以自己的名字、按项目注册（见上文），不在 `computer` 里。

- **插件自带 Prompts**：如果插件的 MCP 服务声明了 `prompts` 能力（`prompts/list` 与 `prompts/get`），Cage 会自动聚合转发这些 Prompt。Prompt 的名称、标题、说明、参数说明以及运行时返回的内容同样适用上述保留词规则；`commands` 由内置命令插件保留，重名冲突时后加载的插件会加载失败。
- **自动斜杠指令**：对于向模型提供了工具但未自带同名 Prompt 的插件，Cage 会自动生成一个与插件同名的 MCP Prompt（带可选 `request` 参数），用于在对话中显式触发该插件的工具。仅提供页面工具（`visibility: ["app"]`）的插件不会生成面向模型的 Prompt。
- **调用方式**：在 Claude Code 中输入 `/mcp__computer__<指令名>`（例如 `/mcp__computer__clock` 或 `/mcp__computer__commands`），在 Claude Desktop 中通过输入框的 `/` 或 `+` 菜单选用 `computer` 下的指令即可显式触发；工具执行仍遵守原有的授权与审批边界。

### 工具给谁用

工具默认既提供给 Claude，也可以被插件自己的页面调用。只想给其中一方时，在工具的 `_meta.ui.visibility` 里写明（这是 MCP Apps 定义的字段）：

```json
{
  "name": "disconnect",
  "description": "Leave the network.",
  "inputSchema": { "type": "object", "properties": {} },
  "_meta": { "ui": { "visibility": ["app"] } }
}
```

| 写法 | 含义 |
| --- | --- |
| 不写，或 `["model", "app"]` | Claude 和页面都能用 |
| `["app"]` | 只给页面：不出现在 Claude 的工具列表里，Claude 也调用不了。适合只应由用户亲手点的操作 |
| `["model"]` | 只给 Claude：页面调用不了 |
| `[]` | 谁都不能用 |

这条限制由应用执行，不依赖插件自觉。只给页面的工具不占用工具名，不会与其他插件的工具重名冲突。

### 页面

页面显示在 Cage 的工作区里，入口在主侧栏。它运行在沙箱框架中：

- 可以运行脚本，但没有工作台的身份，拿不到任何凭据。
- 只能加载入口文件所在文件夹里的脚本、样式、图片和字体。脚本必须放在单独的文件里，不能写在 HTML 里；样式可以内联，图片可以用 `data:` 地址。
- 不能联网，不能提交表单，不能再嵌套框架，不能使用 Worker 和 `eval`。需要的数据通过调用本插件的工具获得。
- 可以播放自己提供的音频和视频，但只能来自 `data:` 地址或页面用自己的数据生成的 `blob:` 地址（例如把工具返回的 base64 内容转成 Blob 再 `URL.createObjectURL`），不能来自任何外部网址，也不能来自插件目录里的文件；连接仍然一律禁止（`connect-src 'none'`）。没有源的沙箱页面只能用自己手里的数据生成 Blob，所以这不会多出任何联网途径。`ui/initialize` 的结果里 `capabilities.media` 为 `true` 时表示支持（需要 `engines.cage` 至少为 `0.2.5`）。
- 页面没有自己的源，所以 `localStorage`、`alert`、`window.open` 等都不可用。要保存状态请用 `ui/setState`，要提示用户请用 `ui/notify` 或 `ui/confirm`，要打开网址请用 `ui/openUrl`。
- 文件按扩展名识别类型：`.html`、`.htm`、`.js`、`.mjs`、`.css`、`.json`、`.txt`、`.svg`、`.png`、`.jpg`、`.jpeg`、`.gif`、`.webp`、`.ico`、`.woff`、`.woff2`、`.ttf`、`.otf`、`.wasm`。其他扩展名的文件不会提供给页面。单个文件不超过 20 MiB。
- 离开页面时页面会被关闭，下次打开时重新加载。需要保留的内容请用 `ui/setState` 保存。
- 主机插件的页面只能在这台电脑上的应用窗口（或经 SSH 认证的桌面客户端）里调用工具；主机插件总开关关闭时，主机插件的页面不显示。

### 远程主机与自动同步

当 Cage 部署在远程主机（包括云端 Linux 容器与远程 VM 主机）并通过桌面端 SSH 连接时：

- **远程主机插件运行**：远程环境支持运行环境内插件（`guest`）、远程宿主机上的无头命令行/开发类主机插件（`host`）以及内置 `commands` 插件（仅作用于远程宿主机打开的项目目录，不触碰客户端反向共享目录）。
- **自动增量同步**：连上并解锁远程主机后，桌面端会自动把本机兼容的插件同步到远程（单向增量：只新增和升级兼容版本，不删除远程单独安装的插件；不支持目标系统或无头服务器无法使用的屏幕/键鼠类插件会自动跳过）。更新覆盖时旧版本移入远程的 `plugins-removed/` 保留；本机授权（`host-grants.json`）与密钥（`plugin-vault.json`、`plugin-credentials.json`）不会自动同步。
- **审批弹窗回流本机**：远程主机需要确认时，审批请求经加密连接传回当前桌面端，在你本机弹出系统原生确认窗口，并明确标出远程主机名称；离线且未授「始终允许」的请求按拒绝处理。
- **本机插件反向共享**：对于只在你面前的电脑上可用的插件（如 `blender`、`desktop-control`），可在远程工作台的「插件设置 → 共享本机插件给当前远程」中按插件显式开启。开启后，远程环境内的 Claude 调用工具时会经 SSH 隧道传回你本机弹窗审批并执行；断开连接或关闭开关后立即收回，不留残留。
- **扩展页面代理**：远程插件的沙箱页面经本机网关代理并由本机强制施加严格 CSP 与 `sandbox allow-scripts`，不透传远端 Cookie 或策略头。

页面通过 `postMessage` 与工作台通信，消息是 JSON-RPC 2.0 对象。页面必须先调用 `ui/initialize`。

| 方法 | 参数 | 结果 |
| --- | --- | --- |
| `ui/initialize` | `{"protocolVersion":1}` | `{"protocolVersion":1,"plugin","view","presentation":"page"或"floating","theme":{"scheme":"light"或"dark","tokens":{…}},"locale","state","capabilities":{"media":true}}`。`locale` 为当前工作台界面语言；`capabilities.media` 表示页面可以播放 `data:`/`blob:` 音视频（0.2.5 起） |
| `tools/list` | 无 | `{"tools":[{"name","description","inputSchema"}]}` |
| `tools/call` | `{"name","arguments":{…}}` | MCP 的调用结果：`{"content":[…],"structuredContent"?,"isError"?}`。工具名不超过 200 个字符 |
| `ui/openUrl` | `{"url"}` | `{}`。地址必须匹配清单的 `openUrls`，不超过 4096 个字符，在应用的内置浏览器里打开 |
| `ui/confirm` | `{"title","message","confirmLabel"?,"danger"?}` | `{"confirmed":true或false}`。标题不超过 200 个字符，正文不超过 2000，按钮文字不超过 40 |
| `ui/copy` | `{"text"}` | `{}`。不超过 64 KiB |
| `ui/notify` | `{"message","tone"?:"info"或"error"}` | `{}`。不超过 500 个字符 |
| `ui/requestSecret` | 与 `POST /v1/secrets/request` 相同的对象，见「密钥与节点出口」 | `{"handle","created"}`。Cage 弹出自己的「添加密钥」窗口，值只在这个窗口里输入，页面拿不到。用户取消返回 -32001，超出清单范围等返回 -32002，`error.data.code` 是平台错误码。需要清单声明 `platform.secrets` |
| `ui/setState` | `{"state":<任意 JSON>}` | `{}`。序列化后不超过 64 KiB，超过时返回 -32002。下次 `ui/initialize` 时在 `state` 里取回。状态保存在当前窗口，不跨设备同步 |
| `ui/resize` | `{"width"?,"height"?}` | 调整 `floating` 浮窗的宽高（宽度钳位到 `220`–`720`，高度钳位到 `80`–`720`，并返回生效的尺寸）；非浮窗视图仅校验并返回钳位值 |

`theme.tokens` 是工作台当前主题的颜色，名称为 `paper`、`ink`、`strong`、`muted`、`line`、`chrome`、`hover`、`selected`、`accent`、`link`、`focus`、`input`、`button`、`button-ink`、`success`、`danger`。值是 CSS 颜色，主题未定义的名称不会出现。

工作台会向页面发两种通知：`ui/themeChanged`（`{"scheme","tokens"}`）和 `ui/visibilityChanged`（`{"visible"}`）。离开页面时页面会被关闭，所以 `ui/visibilityChanged` 只在整个窗口被隐藏或恢复时发出。

错误码：

| 代码 | 含义 |
| --- | --- |
| -32001 | 用户在确认窗口里拒绝了，或无法弹出确认窗口 |
| -32002 | 不允许：尚未初始化、调用的工具不提供给页面、地址不匹配 `openUrls`、超出限制、不在这台电脑的窗口里 |
| -32003 | 插件没有在运行，或页面没有绑定服务 |
| -32004 | 工具调用 60 秒没有结果。等待用户确认的时间不计在内 |
| -32005 | 工具执行出错，或地址无法打开 |
| -32700、-32600、-32601、-32602 | JSON-RPC 的标准错误：消息无法解析、不是有效请求、没有这个方法、参数不对 |

页面发出的单条消息不超过 1 MiB（按序列化后的字符数计算），同一页面同时进行的请求不超过 8 个。工具自己报告的失败不算协议错误，返回结果并带 `isError: true`。

最小的页面脚本。用 `<script type="module" src="app.js"></script>` 加载，因为其中用到了顶层 `await`：

```js
const waiting = new Map();
let nextId = 1;

function request(method, params) {
  return new Promise((resolve, reject) => {
    const id = nextId++;
    waiting.set(id, { resolve, reject });
    window.parent.postMessage({ jsonrpc: "2.0", id, method, params }, "*");
  });
}

window.addEventListener("message", event => {
  const message = event.data;
  if (event.source !== window.parent || !message || message.jsonrpc !== "2.0") return;
  const pending = waiting.get(message.id);
  if (!pending) return; // 通知：按 message.method 处理
  waiting.delete(message.id);
  if (message.error) pending.reject(new Error(message.error.message));
  else pending.resolve(message.result);
});

await request("ui/initialize", { protocolVersion: 1 });
const result = await request("tools/call", { name: "system_status", arguments: {} });
```

### 本地调试

1. 把插件目录放进配置目录的 `plugins/` 下，目录名与 `name` 相同。
2. 在插件页点击「重新加载」。清单有问题时，插件会列出并显示原因。
3. 修改文件后再次「重新加载」。环境内插件的文件会在这时重新同步。

用插件工坊开发环境内插件时，不必每改一版都审查：第一次审查安装之后，在插件详情页打开开发模式（默认关闭），Claude 后续提交的版本在权限等不变时就会自动安装并重新加载（见上文「开发模式」）。改动了权限、运行位置、设置项、页面可打开的网址或桌面应用时，仍会回到待审核草稿等你审查。

MCP 服务可以脱离 Cage 单独测试：它只是一个读标准输入、写标准输出的程序。

### 上架到市场

市场的规则、打包方法和收录要求见 [cage-plugins](https://github.com/Lee-xeo/cage-plugins)。向市场提交新插件或界面/交互变更时，请按仓库的 PR 模板填写插件信息、权限、数据流向与实测范围，并在 PR 描述中直接拖入插件在 Cage 中的**真实运行效果图**（截图、GIF 或短录屏，上传前遮盖敏感信息，不要提交进插件目录或压缩包）。

应用安装市场里的插件时还会检查：压缩包解压后不超过 100 MiB、不超过 2000 个文件；索引里写的权限必须与插件清单完全一致。

索引条目可以带 `source`（说明上游开源项目：`project`、`version`、`license`、`url`）与 `runtime`（运行环境标识，如 `python3`、`node`、`npx`、`uv`、`powershell`）。格式不对时应用不显示它们，插件照常列出。它们由市场的打包脚本生成，不写进 `plugin.json`：较早的应用读取清单时不接受未知字段。

### 尚未提供

规范里已经预留、应用还没有实现的部分：

- `contributes.uriHandlers`（处理自定义协议的链接）和 `activationEvents`：字段名已预留，清单里可以写，但不生效，格式也还没有定下来，现在请不要使用。
- 一个插件多个 MCP 服务。
- MCP 服务主动发出的通知不会转给页面，页面需要自己定时调用工具取最新状态。

## 示例

- [`clock`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/clock)：最小的主机插件，旧格式，一个工具。
- [`desktop-control`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/desktop-control)：主机插件，查看屏幕并使用键鼠，声明了 `screen` 和 `input` 权限。
- [`system-status`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/system-status)：环境内插件，一个页面加一个工具。
- [`browser`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/browser)：环境内插件，用环境里的 Chromium 浏览网页，基于 microsoft/playwright-mcp。
- [`excel-workbooks`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/excel-workbooks)、[`word-documents`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/word-documents)、[`powerpoint-slides`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/powerpoint-slides)：环境内插件，读写 Office 文件，不需要安装 Office 或本机 `uv`，通过 `launcher.py` 按 `pylock.json` SHA-256 锁定校验启动。
- [`blender`](https://github.com/Lee-xeo/cage-plugins/tree/main/plugins/blender)：主机插件，操作正在运行的 Blender，基于 ahujasid/blender-mcp。
- [`antigravity-accounts`](examples/antigravity-accounts/)：账号适配器示例，只有说明和清单。演示怎样引用另一个插件的桌面应用、声明共用路径和 `searchClient`。

向市场提交插件的方法见 [cage-plugins](https://github.com/Lee-xeo/cage-plugins)。
