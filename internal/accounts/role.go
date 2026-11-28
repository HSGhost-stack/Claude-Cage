package accounts

// Role is the plugin role of an account adapter: a plugin that declares it
// tells Cage, for each account of an application it describes, who is
// signed in and how much quota is left. Its tools are called by Cage only,
// never offered to the model or to the plugin's own page.
const Role = "accounts"

// The tools of the accounts role. Cage passes every call an "account"
// argument: {"id", "home", "default"}, where home is the account's home
// folder in the environment and default marks the application's own,
// unmanaged instance.
const (
	// ToolIdentity answers {logged_in, email, organization, plan, display}.
	ToolIdentity = "account_identity"
	// ToolQuota answers {status, scope, windows: [Window...]}.
	ToolQuota = "account_quota"
	// ToolEvents (optional) answers {events: [{kind, model, at}]}: the
	// recent failures the application reported.
	ToolEvents = "account_events"
	// The handoff extension: move a conversation to another account.
	ToolHandoffPrepare = "account_handoff_prepare"
	ToolHandoffApply   = "account_handoff_apply"
	// The token_stats extension: daily token counts, as token_usage.py.
	ToolTokenStats = "account_token_stats"
)

// RoleTools are the tools the role reserves for Cage.
var RoleTools = []string{ToolIdentity, ToolQuota, ToolEvents, ToolHandoffPrepare, ToolHandoffApply, ToolTokenStats}

// RequiredTools are those every account adapter implements.
var RequiredTools = []string{ToolIdentity, ToolQuota}

// Extensions an adapter may offer, and the tools each needs.
const (
	ExtensionHandoff    = "handoff"
	ExtensionTokenStats = "token_stats"
)

// ExtensionTools are the tools each extension needs.
var ExtensionTools = map[string][]string{
	ExtensionHandoff:    {ToolHandoffPrepare, ToolHandoffApply},
	ExtensionTokenStats: {ToolTokenStats},
}

// Quota statuses an adapter may report. Any other value counts as
// StatusError.
const (
	StatusReported      = "reported"
	StatusPartial       = "partial"
	StatusUnavailable   = "unavailable"
	StatusNotApplicable = "not_applicable"
	StatusError         = "error"
)
