# 组合多个 Agent 插件

从 Cage 0.2.15 起，多个插件可以用同一个 `app` 分别提供终端、账号、桌面和历史。注册表每次读取已启用且通过版本检查的声明。停用或卸载其中一个插件时，其余声明会重新参与选择，无需改写用户设置。

## 用 Pi 接入第三方 CLI

本地市场的 `pi-cli-0.1.0.tar.gz` 只需要一份环境内插件声明。它不要求多账号、桌面程序或历史读取器。以下为核心字段，省略了可选的项目搜索配置。

```json
{
  "name": "pi-cli",
  "version": "0.1.0",
  "description": "Pi CLI",
  "kind": "guest",
  "permissions": [],
  "engines": { "cage": ">=0.2.14" },
  "contributes": {
    "cliApps": [{
      "app": "pi",
      "title": "Pi",
      "npm": "@earendil-works/pi-coding-agent@1.10.0",
      "command": ["pi"],
      "resume": ["--continue"]
    }]
  }
}
```

`app` 也是 `cage pi` 的命令词。市场包另外声明了 `searchClient`，配置文件是 `~/.pi/agent/mcp.json`。在独立插件中为同一应用增加账号功能时，继续使用 `app: "pi"`，按[账号适配器协议](plugins.md)声明登录方式、工具和搜索配置。测试中的 `pi-accounts` 是模拟插件。只有 CLI 时，手机可以打开终端，结构化历史需要另装会话读取器。

## 各项如何选择

同一优先级按插件名升序排列。每项只取一个提供者。内置 Claude 保留自己的入口，插件不能覆盖。一个清单内部仍需遵守原有的重复声明检查。

| 能力 | 选择规则 |
| --- | --- |
| 终端 | 优先使用 `cliApps`，其次是可用账号插件的 `cli`、插件的 `clients[].cli`、内置客户端。命令、固定参数、npm 包和 `resume` 始终来自同一份声明。 |
| 账号 | 由第一个 `accounts` 适配器管理登录、账号目录、调度、额度和启动环境。该适配器离线时不会自动委托给另一个账号插件。 |
| 桌面 | 按账号声明、客户端声明、内置客户端的顺序解析 `desktopApp`，优先可用的目标。局部 ID 属于写下它的插件。跨插件引用写作 `插件名/应用ID`。仅声明 `desktopApps` 不会自动关联同名 Agent。 |
| 项目搜索 | 按独立 CLI、账号、客户端插件、内置客户端的顺序选一份完整的搜索配置。账号插件存在时，工具注册覆盖各个账号的 HOME。 |
| 历史 | 独立选择第一个 `conversations` 读取器，保留它的所有 `sources`。当前读写路径按应用、账号、会话 ID 定位，不能凭 ID 区分不同读取器。多个来源应由同一读取器声明。 |

工作台、手机和主机命令共用终端启动脚本。账号插件正常时，先选账号，按选中的 HOME 展开账号环境和附加参数，再用 CLI 插件的程序启动。登录命令只在程序名相同时使用托管包。自定义启动命令换了程序名就跳过 npm 包。继续上次对话或按 ID 接续时保留原程序。

首次启动将程序装在原始 HOME 的 `~/.local/share/agent-cli/<CLI 插件名>/` 下。各账号共用程序，各自使用自己的 HOME。卸载账号插件会恢复独立 CLI。卸载 CLI 时只清理它管理的程序，仍启用的账号插件可回到自己的 `cli` 声明，此时环境需要已有该程序。卸载不会替用户安装另一份程序。

## 诊断

查看 `GET /api/agents` 的 `providers` 和 `provider_issues`。旧字段 `source` 只表示主声明。下面是一个账号适配器未启动时的响应节选。

```json
{
  "id": "pi",
  "accounts": false,
  "providers": { "terminal": "pi-cli", "accounts": "pi-accounts", "project_search": "pi-cli" },
  "provider_issues": [
    { "capability": "accounts", "plugin": "pi-accounts", "code": "adapter_stopped" }
  ]
}
```

- `adapter_stopped`、`tool_missing` 和 `app_missing` 指明受影响的能力。账号页仍显示故障。独立 CLI 可以在默认 HOME 启动，不带故障账号插件的参数或环境。指定账号 ID 或已保存的账号名会报错。若要把同名参数传给 CLI，用 `cage pi -- 参数`。
- `duplicate_app` 表示某项已有提供者。条目的 `plugin` 是未选用的插件，`detail` 是选中的插件或桌面引用。停用前者不会影响当前选择，停用后者会重新解析。
- `duplicate_command` 表示不同应用争用同一命令词。账号应用优先，其余按注册顺序。后者的 `problem_code` 会明确标出冲突。调整命令词或停用冲突声明后再试。

## 隔离验证

在 Cage 仓库根目录运行。常规测试使用临时插件目录和模拟账号适配器，覆盖默认启动、指定账号、登录、继续对话、桌面、历史、重复声明和独立卸载。

```sh
go test ./internal/workbench -run 'TestAgentComposition|TestCLIAppRegistry|TestCLIPackageLifecycle' -count=1
node --test ui/src/project-agents.test.mjs
```

Linux 下可提供真实市场归档。额外指定一份已缓存 Pi 及其依赖的临时 npm 缓存副本，会在两个临时 HOME 下实际运行 `pi --version`，验证共用一个安装目录。npm 以离线模式运行。未提供缓存时会跳过执行子测试。

```sh
CAGE_TEST_PI_ARCHIVE=/path/to/dist/pi-cli-0.1.0.tar.gz \
CAGE_TEST_NPM_CACHE=/path/to/disposable-npm-cache \
go test ./internal/workbench -run '^TestPiMarketComposition$' -count=1 -v
```

该检查不启动 Cage 环境，不访问真实账号，也不验证模型请求、手机实机连接或桌面窗口交互。
