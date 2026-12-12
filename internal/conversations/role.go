// Package conversations names the plugin role through which Cage reads an
// agent's conversations and, where the plugin can, continues them: the
// phone lists every agent's conversations the way it lists Claude's.
package conversations

// Role is the plugin role of a conversation adapter. A plugin that declares
// it describes, in contributes.conversations, where an application's
// conversations come from, and answers the tools below for one account's
// home at a time. Like the accounts role, its tools are Cage's only, never
// offered to the model or to a page.
const Role = "conversations"

// The tools of the role. Every call carries "account": {"id", "home",
// "default"}, as the accounts role's do.
const (
	// ToolList answers {conversations: [Summary...]} for the folders named
	// in "workspaces" (paths in the environment), newest first.
	ToolList = "conversations_list"
	// ToolRead answers a Transcript for "id"; with "known" (the token of
	// the last answer) it may answer {unchanged: true, token}.
	ToolRead = "conversation_read"
	// ToolSend (the send extension) gives "text" to conversation "id", or
	// starts one in "workspace" when id is empty, and answers a Transcript.
	ToolSend = "conversation_send"
	// ToolStop (the send extension) stops the answer in progress.
	ToolStop = "conversation_stop"
	// ToolRespond (the send extension) answers an approval the agent asked
	// for: "approval" and "allow".
	ToolRespond = "conversation_respond"
	// ToolAction runs a declared, confirmed source action on an existing
	// conversation. See docs/conversation-actions.md for inputs and result.
	ToolAction = "conversation_action"
)

// RoleTools are the tools the role reserves for Cage.
var RoleTools = []string{ToolList, ToolRead, ToolSend, ToolStop, ToolRespond, ToolAction}

// Source kinds: a conversation of the terminal program or of the desktop
// application.
const (
	KindCLI     = "cli"
	KindDesktop = "desktop"
)
