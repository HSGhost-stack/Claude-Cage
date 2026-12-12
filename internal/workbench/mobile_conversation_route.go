package workbench

import (
	"net/http"
	"strings"
)

// Capabilities are independent of the workbench UI version. The phone also
// checks the current provider's source, accounts and available actions.
var mobileConversationCapabilities = []string{
	"conversation.management", "conversation.handoff", "conversation.actions",
	"conversation.route-tilde", "conversation.views",
}

// The existing Android shell accepts only plain routes. Conversation IDs
// can contain a colon but never a tilde, so one substitution suffices.
// Decode before dispatch, including writes and handoffs, without changing
// the original ID in the catalog, archive, adapter calls or PC routes.
func mobileConversationRoute(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id := r.PathValue("id"); strings.Contains(id, "~") {
			r.SetPathValue("id", strings.ReplaceAll(id, "~", ":"))
		}
		next(w, r)
	}
}
