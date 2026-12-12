package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Plugin readers may be read-only. Cage owns its labels, order and archive
// without ever writing to a provider's transcript. The identity is the same
// as the transcript route: changing source or project does not fork a chat.
type conversationPreference struct {
	Title    string               `json:"title,omitempty"`
	Pinned   bool                 `json:"pinned,omitempty"`
	Archived bool                 `json:"archived,omitempty"`
	Snapshot *conversationArchive `json:"snapshot,omitempty"`
}

type conversationArchive struct {
	Agent        string    `json:"agent"`
	Account      string    `json:"account"`
	AccountTitle string    `json:"account_title"`
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Source       string    `json:"source"`
	Workspace    string    `json:"workspace"`
	Title        string    `json:"title"`
	Pinned       bool      `json:"pinned"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func conversationPrefKey(agent, account, id string) string {
	return agent + "/" + account + "/" + id
}

func (s *Server) conversationPreferencePath() string {
	return filepath.Join(s.profile, "conversation-preferences.json")
}

// writePrivate atomically replaces the entire file. A failed read must never
// let a subsequent edit overwrite the user's other records.
func (s *Server) conversationPreferences() (map[string]conversationPreference, error) {
	prefs := make(map[string]conversationPreference)
	data, err := os.ReadFile(s.conversationPreferencePath())
	if errors.Is(err, os.ErrNotExist) {
		return prefs, nil
	}
	if err != nil || json.Unmarshal(data, &prefs) != nil || prefs == nil {
		return nil, errors.New("无法读取会话管理记录")
	}
	return prefs, nil
}

func (s *Server) archivedConversations(granted map[string]bool) ([]conversationArchive, error) {
	prefs, err := s.conversationPreferences()
	if err != nil {
		return nil, err
	}
	list := []conversationArchive{}
	for _, p := range prefs {
		if p.Archived && p.Snapshot != nil && granted[p.Snapshot.Workspace] {
			list = append(list, *p.Snapshot)
		}
	}
	slices.SortFunc(list, func(a, b conversationArchive) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return list, nil
}

func (s *Server) manageConversation(w http.ResponseWriter, r *http.Request) {
	var input struct {
		sessionMetadataInput
		Workspace string `json:"workspace"`
		Source    string `json:"source"`
	}
	if !readJSON(w, r, &input) || !s.mobileUnlocked(w, r) {
		return
	}
	action := r.PathValue("action")
	agent, account, id := r.PathValue("agent"), r.PathValue("account"), r.PathValue("id")
	if !conversationAccountID.MatchString(agent) || !conversationAccountID.MatchString(account) || !conversationID.MatchString(id) || id == "new" {
		http.Error(w, "会话标识无效", 400)
		return
	}
	if action == "metadata" {
		if input.Title == nil && input.Pinned == nil {
			http.Error(w, "请选择要修改的会话信息", 400)
			return
		}
		if input.Title != nil {
			*input.Title = strings.TrimSpace(*input.Title)
			if *input.Title == "" || utf8.RuneCountInString(*input.Title) > 100 {
				http.Error(w, "会话名称需要 1 至 100 个字符", 400)
				return
			}
		}
	}
	row := conversationArchive{Agent: agent, Account: account, ID: id}
	if action != "restore" {
		item, err := s.selectedConversation(r.Context(), agent, account, input.Source, input.Workspace, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if action == "archive" && item.Running {
			http.Error(w, "会话正在运行", http.StatusConflict)
			return
		}
		app, ok := s.conversationApp(agent)
		source, known := sourceOf(app, input.Source)
		if !ok || !known {
			http.Error(w, "会话来源不可用", 404)
			return
		}
		row.Kind, row.Source, row.Workspace = source.Kind, input.Source, input.Workspace
		row.Title = mobileTrim(strings.TrimSpace(item.Title), 200)
		row.UpdatedAt = time.Now().UTC()
		for _, a := range s.conversationAccounts(agent) {
			if a.ID == account {
				row.AccountTitle = a.Title
				break
			}
		}
	}
	s.saveConversationPreference(w, r, action, row, input.sessionMetadataInput)
}

// Serialize read/modify/write only after the (potentially slow) reader call.
func (s *Server) saveConversationPreference(w http.ResponseWriter, r *http.Request, action string, row conversationArchive, input sessionMetadataInput) {
	s.conversationPrefMu.Lock()
	defer s.conversationPrefMu.Unlock()
	if !s.mobileUnlocked(w, r) {
		return
	}
	prefs, err := s.conversationPreferences()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	key := conversationPrefKey(row.Agent, row.Account, row.ID)
	p := prefs[key]
	if action == "restore" {
		// The archive remains manageable if an adapter was stopped or uninstalled.
		if !p.Archived || p.Snapshot == nil {
			http.Error(w, "未找到已归档会话", 404)
			return
		}
		// A formerly standalone project can now be a secondary folder.
		// Use the same individual grants as the archive list.
		paths, err := s.projectPaths()
		if err != nil {
			http.Error(w, "无法读取已授权的项目", 500)
			return
		}
		if !slices.Contains(paths, p.Snapshot.Workspace) {
			http.Error(w, "项目未授权或已不可用", 403)
			return
		}
		p.Archived, p.Snapshot = false, nil
	} else if p.Archived {
		http.Error(w, "会话已归档", http.StatusConflict)
		return
	} else if action == "archive" {
		if p.Title != "" {
			row.Title = p.Title
		}
		row.Pinned = p.Pinned
		p.Archived, p.Snapshot = true, &row
	} else {
		if input.Title != nil {
			p.Title = *input.Title
		}
		if input.Pinned != nil {
			p.Pinned = *input.Pinned
		}
	}
	if p == (conversationPreference{}) {
		delete(prefs, key)
	} else {
		prefs[key] = p
	}
	if err := writePrivate(s.conversationPreferencePath(), prefs); err != nil {
		http.Error(w, "设置未保存，请检查配置目录权限和磁盘空间", 500)
		return
	}
	jsonReply(w, map[string]any{"ok": true})
}
