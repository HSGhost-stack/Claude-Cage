# 让 PC 和手机共用插件会话动作

从支持会话动作的 Cage 0.2.15 构建开始，插件可以在已有会话中增加操作，无需给每个 Agent 单独修改工作台。手机界面通过 `/api/mobile/agents` 返回的 `capabilities` 检查 `conversation.actions`，PC 使用 `/api/conversation-agents` 中来源的动作列表。旧主机未声明能力时手机不会显示入口。

## 声明

插件使用 `kind: "guest"`、`roles: ["conversations"]`、`engines.cage: ">=0.2.15"`。在现有的 `contributes.conversations` 数组中添加来源和动作，例如下面的数组项。

```json
{
  "app": "example",
  "sources": [{
    "id": "cli",
    "kind": "cli",
    "continue": { "terminal": ["resume", "{id}"] },
    "actions": [
      { "id": "fork", "title": "创建会话分支", "confirm": "在同一账号下复制这段对话，保留原记录。", "input": "分支名称" },
      { "id": "summary", "title": "生成摘要", "confirm": "为本次会话生成摘要？" }
    ]
  }]
}
```

每个来源至多 8 个动作。`id` 在来源内唯一，最长 40 个字符，使用小写字母、数字和分隔用的短横线。`title` 和 `confirm` 必填，分别至多 80 和 200 个 UTF-8 字节。`input` 是可选的单行输入框标签，至多 80 字节。声明它后用户必须填写 1 至 256 个字符。未声明时不会发送输入值。所有动作均要求用户确认。

## 实现

同一个会话插件通过已有 MCP 服务器声明角色工具 `conversation_action`，工具仅由 Cage 调用，沿用角色审批。保留 `conversations_list` 和 `conversation_read`。插件工具收到的参数示例如下。

```json
{
  "account": { "id": "work", "home": "/home/example", "default": false },
  "id": "thread:42",
  "source": "cli",
  "action": "fork",
  "input": "第二版布局",
  "workspaces": ["/project"],
  "request_id": "ecfdce29-b4f8-4805-85f1-f53e36ed7f50"
}
```

- 只操作指定账号和项目内的会话，按来源与动作 ID 分派。插件应在写入前再次核对当前状态，并按请求编号去重，避免网络中断后重复创建。输入值始终按数据处理。
- 成功返回 `{"ok":true,"message":"分支已创建"}`。可使用 MCP 的结构化结果或 JSON 文本。消息以纯文本显示，最多 500 字节。失败使用 MCP 的 `isError` 并说明原因。
- 工作台只显示已运行的适配器和当前清单都支持的动作。确认请求包含插件名和完整动作声明，主机重新匹配声明、账号、项目授权和未缓存的会话列表，拒绝执行已归档、运行中或来源不匹配的会话动作。用户不能通过动作请求指定任意工具或文件夹。执行成功后主机会清除会话列表缓存。
- 置顶、重命名和归档仍由主机保存在本地。支持只读历史的插件无需实现动作工具。新动作只能由声明该会话来源的插件实现。

## 精确接续

`continue.terminal` 的非空参数列表必须包括且仅包括一个独立的 `"{id}"` 参数。工作台用当前会话标识替换它，并在启动前重新核对账号、项目、来源和会话状态。仅支持“继续最近一条”的程序不应声明此字段，可使用面向终端的 `cli.resume`。插件应保证命令实际打开给定 ID，框架无法替第三方程序确认其内部行为。
