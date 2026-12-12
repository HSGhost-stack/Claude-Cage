# 手机插件会话视图

手机工作台 1.0.1 支持按 Agent 提供会话视图。插件可以和会话读取器一起发，也可以单独发。首次发送消息仍由工作台完成，等主机返回真实 ID 并列出会话后才开启自定义页面。

## 声明与选择

下面的配置放在插件清单的 `contributes` 下。插件还需要满足 `mobileViews` 已有的版本和路径规则。需要调用插件工具时可加上插件已声明的 `server`。

```json
{
  "mobileViews": [
    { "kind": "page", "id": "chat", "title": "项目回顾", "entry": "phone/chat.html", "agent": "sample" }
  ]
}
```

工作台按当前会话的 Agent 和来源选择页面。来源的 `provider` 与插件名相同且该插件仅提供一个匹配页面时，工作台自动进入。若有多个候选页面，用户可在标准视图里选择。独立视图插件和内置会话的页面需要用户确认，确认范围限定在当前会话、账号、来源和页面。普通插件页面仍从侧栏打开。

用户可以随时切回标准视图，继续使用接续、账号交接等功能。插件停用、移除、声明的服务不可用或未在 8 秒内完成初始化时，工作台恢复标准视图。通过 `ui/initialize` 后插件自身的业务错误由插件处理。声明 `agent` 的页面只在支持插件页面的手机壳内展示。

## 初始化

页面使用[插件页面协议](plugins.md)，在沙盒 iframe 内向父窗口发送初始化请求。示例展示如何读取本次会话标识。

```js
window.addEventListener("message", event => {
  if (event.source !== parent || event.data?.id !== 1) return;
  const { capabilities, conversation } = event.data.result || {};
  if (!capabilities?.conversation) return;
  document.querySelector("#thread").textContent = conversation.id;
});
parent.postMessage({ jsonrpc: "2.0", id: 1, method: "ui/initialize", params: { protocolVersion: 1 } }, "*");
```

初始化结果保留页面协议原有字段，并增加 `capabilities.conversation: true` 和 `conversation`。示例值为 `{"agent":"sample","account":"default","id":"thread:1","source":"term"}`。内置会话缺少归属信息时账号值为空字符串。工作台不传会话正文、标题和项目路径。插件仍仅能调用自身向页面开放的工具。请使用原始 ID 调用适配器。

## 主机兼容

工作台 1.0.1 的 `minCage` 为 0.2.14。手机从 `GET /api/mobile/agents` 读取 `capabilities` 字符串数组。显式空数组表示没有扩展能力，未知项忽略。旧主机缺少数组时，工作台沿用 `management`、`handoff_targets` 和 `mobileViews.agent` 的已有信息。没有来源提供者信息时页面需要手动选择。

| 能力 | 额外判断 |
| --- | --- |
| `conversation.management` | 操作前核对当前项目、来源和运行状态 |
| `conversation.handoff` | 仅允许主机提供的目标账号 |
| `conversation.actions` | 仅展示来源声明的操作 |
| `conversation.views` | 需要手机壳支持、匹配的插件页面及可见会话 |
| `conversation.route-tilde` | 移动端请求路径中会话 ID 的冒号以波浪号表示 |

适配器的 ID 不允许波浪号。手机把 ID `thread:1` 发往 `/api/mobile/conversations/sample/default/thread~1`，主机在交给现有读写和归档逻辑前还原冒号。PC 和插件侧仍用原始 ID，查询参数不变。旧主机缺少此能力时，工作台提示升级电脑上的 Cage，普通 ID 继续使用。以上变化不需要重新发布已支持手机工作台和插件页面的 APK。
