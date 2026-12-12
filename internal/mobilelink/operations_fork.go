package mobilelink

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// The host's list of this fork's phone routes: every agent's conversations
// and what plugins add to the phone. allowed asks forkAllowed first.

var (
	conversationRoute = regexp.MustCompile(`^/api/mobile/conversations/[A-Za-z0-9][A-Za-z0-9_-]{0,63}/[A-Za-z0-9][A-Za-z0-9_-]{0,63}/[A-Za-z0-9][A-Za-z0-9_.:~-]{0,127}(/send|/stop|/respond|/terminal|/handoff|/metadata|/archive|/restore|/action)?$`)
	knownQuery        = regexp.MustCompile(`^known=[A-Za-z0-9_.:%-]{1,256}$`)
	workspaceQuery    = regexp.MustCompile(`^workspace=[A-Za-z0-9_.~%-]+$`)
	viewFileRoute     = regexp.MustCompile(`^/api/mobile/views/files/[a-z0-9][a-z0-9-]{0,63}/[a-z0-9][a-z0-9-]{0,39}/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*$`)
	viewIconRoute     = regexp.MustCompile(`^/api/mobile/views/icon/[a-z0-9][a-z0-9-]{0,63}/[a-z0-9][a-z0-9-]{0,39}$`)
)

func forkAllowed(method string, u *url.URL) bool {
	path, query := u.Path, u.RawQuery
	switch {
	case path == "/api/mobile/agents" || path == "/api/mobile/views" || path == "/api/mobile/apps":
		return method == http.MethodGet && query == ""
	case path == "/api/mobile/conversations":
		return method == http.MethodGet && len(query) <= 2048 && workspaceQuery.MatchString(query)
	case path == "/api/mobile/views/call" || path == "/api/mobile/views/action" || path == "/api/mobile/agents/hidden":
		return method == http.MethodPost && query == ""
	case viewIconRoute.MatchString(path):
		return method == http.MethodGet && query == ""
	case viewFileRoute.MatchString(path):
		if method != http.MethodGet || query != "" || len(path) > 512 {
			return false
		}
		for _, segment := range strings.Split(path, "/") {
			if segment == "." || segment == ".." {
				return false
			}
		}
		return true
	}
	match := conversationRoute.FindStringSubmatch(path)
	if match == nil {
		return false
	}
	if match[1] != "" {
		return method == http.MethodPost && query == ""
	}
	return method == http.MethodGet && (query == "" || knownQuery.MatchString(query))
}
