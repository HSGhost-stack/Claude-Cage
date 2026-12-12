package hostbridge

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
	"github.com/Lee-xeo/Claude-Cage/internal/conversations"
)

// What a plugin adds to the phone: where an application's conversations
// come from (contributes.conversations), and pages, cards and quick actions
// of its own (contributes.mobileViews). Both are this fork's; the checks
// below are called from Manifest.validate.

// guestRole reports whether a role is filled by a plugin of the
// environment: the accounts role and the conversations role read files
// that are there.
func guestRole(role string) bool { return role == accounts.Role || role == conversations.Role }

// mobileSince is the first application version that reads them.
var mobileSince = [3]int{0, 2, 13}
var conversationActionsSince = [3]int{0, 2, 15}

// ConversationsApp says where one application's conversations come from.
type ConversationsApp struct {
	// App is the application, as a client or accounts declaration names it.
	App     string               `json:"app"`
	Sources []ConversationSource `json:"sources"`
}

// ConversationSource is one kind of conversation of the application: those
// of its terminal program, or of its desktop application.
type ConversationSource struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	// Continue says how a conversation of this source goes on. Without it
	// the phone shows the conversation only.
	Continue *ConversationContinue `json:"continue,omitempty"`
	Actions  []ConversationAction  `json:"actions,omitempty"`
}

// ConversationAction is dispatched by the source's own conversation_action
// role tool. It cannot choose an arbitrary tool, account or program.
type ConversationAction struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Confirm string `json:"confirm"`
	Input   string `json:"input,omitempty"`
}

func validActionLabel(text string, limit int) bool {
	return len(text) <= limit && validArgument(text) && strings.TrimSpace(text) == text
}

// ConversationContinue: the ways a conversation goes on.
type ConversationContinue struct {
	// Send: the adapter's conversation_send continues it from the phone.
	Send bool `json:"send,omitempty"`
	// Terminal are the terminal program's arguments that resume it, with
	// {id} for the conversation.
	Terminal []string `json:"terminal,omitempty"`
	// Desktop: it goes on in the desktop application's window.
	Desktop bool `json:"desktop,omitempty"`
}

// A history row must identify the selected conversation exactly. CLI.Resume
// (unrelated to a specific row) may still resume the latest conversation.
func (c *ConversationContinue) ExactTerminal() bool {
	if c == nil {
		return false
	}
	found := false
	for _, arg := range c.Terminal {
		if arg == "{id}" && !found {
			found = true
		} else if strings.Contains(arg, "{id}") {
			return false
		}
	}
	return found
}

// Kinds of mobile view.
const (
	MobileViewPage   = "page"
	MobileViewCard   = "card"
	MobileViewAction = "action"
)

// MobileView is something a plugin adds to the phone: a page in the side
// panel, a card on the overview, or a quick action that calls one of its
// tools. A page or card is the plugin's own HTML in a sandbox, as a desktop
// view is, and reaches only its server's tools.
type MobileView struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Icon     string   `json:"icon,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	Entry    string   `json:"entry,omitempty"`
	Server   string   `json:"server,omitempty"`
	OpenURLs []string `json:"openUrls,omitempty"`
	// Height is a card's height in CSS pixels.
	Height int `json:"height,omitempty"`
	// Tool and Arguments are what an action calls; Confirm, if set, is
	// asked before. With Workspace the call also gets the project the
	// phone shows, as "workspace" (its path in the environment).
	Tool      string          `json:"tool,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Confirm   string          `json:"confirm,omitempty"`
	Workspace bool            `json:"workspace,omitempty"`
	// Agent names an application whose conversation page this page shows
	// instead of the phone's own.
	Agent string `json:"agent,omitempty"`
}

// KindOrPage is the view's kind, page when unset.
func (v MobileView) KindOrPage() string {
	if v.Kind == "" {
		return MobileViewPage
	}
	return v.Kind
}

// Conversations lists the applications whose conversations the plugin reads.
func (m Manifest) Conversations() []ConversationsApp {
	if m.Contributes == nil {
		return nil
	}
	return m.Contributes.Conversations
}

// MobileViews lists what the plugin adds to the phone.
func (m Manifest) MobileViews() []MobileView {
	if m.Contributes == nil {
		return nil
	}
	return m.Contributes.MobileViews
}

func (m Manifest) usesMobile() bool {
	return len(m.Conversations()) > 0 || len(m.MobileViews()) > 0
}

func (m Manifest) checkMobile() error {
	if !m.usesMobile() {
		return nil
	}
	engines := ""
	if m.Engines != nil {
		engines = m.Engines.Cage
	}
	if floor, ok := engineFloor(engines); !ok || slices.Compare(floor[:], mobileSince[:]) < 0 {
		return fmt.Errorf("conversations and mobileViews need engines.cage of at least %d.%d.%d", mobileSince[0], mobileSince[1], mobileSince[2])
	}
	if len(m.Conversations()) > 0 && !m.HasRole(conversations.Role) {
		return fmt.Errorf("conversations need the %s role", conversations.Role)
	}
	if len(m.Conversations()) > 4 {
		return fmt.Errorf("conversations: at most four applications")
	}
	var apps []string
	for _, app := range m.Conversations() {
		if !validID(app.App) || slices.Contains(apps, app.App) {
			return fmt.Errorf("conversations: app %q is not valid or is repeated", app.App)
		}
		apps = append(apps, app.App)
		if len(app.Sources) == 0 || len(app.Sources) > 4 {
			return fmt.Errorf("conversations %s: one to four sources", app.App)
		}
		var ids []string
		for _, source := range app.Sources {
			switch {
			case !validID(source.ID) || slices.Contains(ids, source.ID):
				return fmt.Errorf("conversations %s: source id %q is not valid or is repeated", app.App, source.ID)
			case source.Kind != conversations.KindCLI && source.Kind != conversations.KindDesktop:
				return fmt.Errorf("conversations %s/%s: kind must be cli or desktop", app.App, source.ID)
			case len(source.Title) > 40:
				return fmt.Errorf("conversations %s/%s: title is too long", app.App, source.ID)
			}
			ids = append(ids, source.ID)
			if len(source.Actions) > 0 {
				floor, ok := engineFloor(engines)
				if !ok || slices.Compare(floor[:], conversationActionsSince[:]) < 0 || len(source.Actions) > 8 {
					return fmt.Errorf("conversations %s/%s: up to eight actions need engines.cage >=0.2.15", app.App, source.ID)
				}
				var names []string
				for _, action := range source.Actions {
					if !validID(action.ID) || slices.Contains(names, action.ID) ||
						!validActionLabel(action.Title, 80) || !validActionLabel(action.Confirm, 200) ||
						(action.Input != "" && !validActionLabel(action.Input, 80)) {
						return fmt.Errorf("conversations %s/%s: invalid or repeated action %q", app.App, source.ID, action.ID)
					}
					names = append(names, action.ID)
				}
			}
			if c := source.Continue; c != nil {
				if len(c.Terminal) > 0 && !c.ExactTerminal() {
					return fmt.Errorf("conversations %s/%s: terminal needs exactly one standalone {id} argument", app.App, source.ID)
				}
				if len(c.Terminal) > 8 {
					return fmt.Errorf("conversations %s/%s: at most eight terminal arguments", app.App, source.ID)
				}
				for _, argument := range c.Terminal {
					if !validArgument(argument) || strings.Contains(argument, "${") {
						return fmt.Errorf("conversations %s/%s: terminal argument is not valid", app.App, source.ID)
					}
				}
			}
		}
	}
	servers := []string{}
	for _, server := range m.Contributes.MCPServers {
		servers = append(servers, server.ID)
	}
	if len(m.MobileViews()) > 16 {
		return fmt.Errorf("mobileViews: at most sixteen")
	}
	var views []string
	for _, view := range m.MobileViews() {
		kind := view.KindOrPage()
		switch {
		case !validID(view.ID) || slices.Contains(views, view.ID):
			return fmt.Errorf("mobileViews: id %q is not valid or is repeated", view.ID)
		case view.Title == "" || len(view.Title) > 80:
			return fmt.Errorf("mobileViews %s: title is missing or too long", view.ID)
		case kind != MobileViewPage && kind != MobileViewCard && kind != MobileViewAction:
			return fmt.Errorf("mobileViews %s: kind must be page, card or action", view.ID)
		case view.Icon != "" && !validIcon(view.Icon):
			return fmt.Errorf("mobileViews %s: icon must be a PNG or SVG file inside the plugin", view.ID)
		case view.Server != "" && !slices.Contains(servers, view.Server):
			return fmt.Errorf("mobileViews %s: server %q is not one of mcpServers", view.ID, view.Server)
		case kind != MobileViewAction && !validFile(view.Entry, ".html"):
			return fmt.Errorf("mobileViews %s: entry must be an HTML file inside the plugin", view.ID)
		case kind == MobileViewAction && (view.Entry != "" || view.Server == "" || view.Tool == "" || len(view.Tool) > 64):
			return fmt.Errorf("mobileViews %s: an action names a server and a tool, and no entry", view.ID)
		case kind != MobileViewAction && (view.Tool != "" || len(view.Arguments) > 0 || view.Confirm != "" || view.Workspace):
			return fmt.Errorf("mobileViews %s: tool, arguments, confirm and workspace are for actions", view.ID)
		case kind == MobileViewCard && (view.Height < 60 || view.Height > 400):
			return fmt.Errorf("mobileViews %s: a card's height is between 60 and 400", view.ID)
		case kind != MobileViewCard && view.Height != 0:
			return fmt.Errorf("mobileViews %s: height is for cards", view.ID)
		case view.Agent != "" && (kind != MobileViewPage || !validID(view.Agent)):
			return fmt.Errorf("mobileViews %s: agent is for pages and names an application", view.ID)
		case len(view.Confirm) > 200:
			return fmt.Errorf("mobileViews %s: confirm is too long", view.ID)
		}
		if len(view.Arguments) > 0 {
			var object map[string]any
			if len(view.Arguments) > 4096 || json.Unmarshal(view.Arguments, &object) != nil || object == nil {
				return fmt.Errorf("mobileViews %s: arguments must be a JSON object", view.ID)
			}
		}
		for _, pattern := range view.OpenURLs {
			if !validOpenURL(pattern) {
				return fmt.Errorf("mobileViews %s: openUrls pattern %q is not valid", view.ID, pattern)
			}
		}
		views = append(views, view.ID)
	}
	return nil
}
