package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// The default is a launch preference of this environment, independent of
// any particular CLI's executable, account, or the phone's display filters.
type cliPreferences struct {
	Default  string   `json:"default"`
	Disabled []string `json:"disabled"`
}

func (s *Server) cliPreferencesPath() string {
	return filepath.Join(s.profile, "agent-cli.json")
}

func (s *Server) cliPreferences() cliPreferences {
	var p cliPreferences
	raw, err := os.ReadFile(s.cliPreferencesPath())
	if err == nil && json.Unmarshal(raw, &p) == nil {
		if p.Disabled == nil {
			p.Disabled = []string{}
		}
		return p
	}
	return cliPreferences{Default: claudeAgentID, Disabled: []string{}}
}

var cliAgentID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (p *cliPreferences) validate(agents []agentInfo) error {
	if len(p.Disabled) > 256 {
		return errors.New("停用的 CLI 数量过多")
	}
	for _, id := range p.Disabled {
		if !cliAgentID.MatchString(id) {
			return errors.New("无效的 CLI 标识")
		}
	}
	if p.Disabled == nil {
		p.Disabled = []string{}
	}
	slices.Sort(p.Disabled)
	p.Disabled = slices.Compact(p.Disabled)
	if p.Default != "" && (slices.Contains(p.Disabled, p.Default) || !slices.ContainsFunc(agents, func(a agentInfo) bool {
		return a.ID == p.Default && a.Terminal != nil && a.Problem == ""
	})) {
		return errors.New("默认 CLI 不可用，请重新选择")
	}
	return nil
}

func (s *Server) saveCLIPreferences(w http.ResponseWriter, r *http.Request) {
	var p cliPreferences
	if !readJSON(w, r, &p) {
		return
	}
	if err := p.validate(s.agentInfos()); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := writePrivate(s.cliPreferencesPath(), p); err != nil {
		http.Error(w, "无法保存 CLI 设置，请检查配置目录权限和磁盘空间", http.StatusInternalServerError)
		return
	}
	jsonReply(w, p)
}

// A phone may still have the old menu open. Check the saved switches again
// before creating anything, without closing or hiding existing live terminals.
func (s *Server) cliDisabled(id string) bool {
	return slices.Contains(s.cliPreferences().Disabled, id)
}

func (s *Server) phoneTerminalHidden(id string) bool {
	hidden := s.hiddenSources()
	if slices.Contains(hidden, id+":cli") {
		return true
	}
	if len(hidden) == 0 || id == claudeAgentID {
		return false
	}
	if c, ok := s.conversationApp(id); ok {
		hasCLI := false
		for _, source := range c.app.Sources {
			if source.Kind != "cli" {
				continue
			}
			hasCLI = true
			if !slices.Contains(hidden, id+":"+source.ID) {
				return false
			}
		}
		return hasCLI
	}
	return false
}
