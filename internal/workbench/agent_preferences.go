package workbench

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/kballard/go-shellquote"
)

type agentPreference struct {
	Command    string `json:"command,omitempty"`
	ReuseLogin bool   `json:"reuse_login,omitempty"`
}

// Keep Preferences comparable. On disk and on the wire this is a JSON object
// keyed by registry ID. Store only explicit overrides so plugin updates can
// change their defaults without requiring a settings migration.
type agentPreferences string

func (p agentPreferences) MarshalJSON() ([]byte, error) {
	if p == "" {
		return []byte("{}"), nil
	}
	return []byte(p), nil
}

func (p *agentPreferences) UnmarshalJSON(data []byte) error {
	var values map[string]agentPreference
	if len(data) > 64<<10 || json.Unmarshal(data, &values) != nil || values == nil || len(values) > 256 {
		return errors.New("Agent 设置无效")
	}
	for id, value := range values {
		if !cliAgentID.MatchString(id) {
			return errors.New("无效的 CLI 标识")
		}
		if len(value.Command) > 4096 || strings.ContainsAny(value.Command, "\x00\r\n") {
			return errors.New("Agent 终端命令必须为一行，且不超过 4096 字节")
		}
		value.Command = strings.TrimSpace(value.Command)
		// The bundled adapter owns its legacy single-line launcher syntax.
		// Plugin commands are always argv and must pass the manifest limits.
		if value.Command != "" && id != claudeAgentID {
			if _, err := parseAgentCommand(value.Command); err != nil {
				return err
			}
		}
		if value == (agentPreference{}) {
			delete(values, id)
		} else {
			values[id] = value
		}
	}
	*p = encodeAgentPreferences(values)
	return nil
}

func encodeAgentPreferences(values map[string]agentPreference) agentPreferences {
	if len(values) == 0 {
		return ""
	}
	// Keys and values contain only strings and booleans.
	data, _ := json.Marshal(values)
	return agentPreferences(data)
}

func (p agentPreferences) values() map[string]agentPreference {
	var values map[string]agentPreference
	if p != "" {
		_ = json.Unmarshal([]byte(p), &values)
	}
	return values
}

// A profile has one source of truth per adapter. Keep the bundled adapter's
// fields in their existing disk locations so older clients and native launch
// paths keep working, but expose the same ID map for all agents on the wire.
func (input *Settings) loadAgentPreferences(saved Preferences) {
	input.ClaudeTerminalCommand = claudeTerminalCommand(saved)
	input.ReuseClaudeLogin = saved.ReuseClaudeLogin
	input.AgentPreferences = saved.AgentPreferences
	builtin := agentPreference{ReuseLogin: saved.ReuseClaudeLogin}
	if input.ClaudeTerminalCommand != claudeAgentInfo().Terminal.Command {
		builtin.Command = input.ClaudeTerminalCommand
	}
	input.originalBuiltin = builtin
	if builtin != (agentPreference{}) {
		values := saved.AgentPreferences.values()
		if values == nil {
			values = make(map[string]agentPreference)
		}
		values[claudeAgentID] = builtin
		input.AgentPreferences = encodeAgentPreferences(values)
	}
}

// A settings form may echo old fields alongside the ID map. Respect edits
// to either representation independently. Removing an override resets it,
// even when an old field still echoes the value from the original form.
func (input Settings) profilePreferences() Preferences {
	p := input.Preferences
	values := p.AgentPreferences.values()
	next := values[claudeAgentID]
	if next.Command != input.originalBuiltin.Command {
		p.ClaudeTerminalCommand = next.Command
	}
	if next.ReuseLogin != input.originalBuiltin.ReuseLogin {
		p.ReuseClaudeLogin = next.ReuseLogin
	}
	if _, ok := values[claudeAgentID]; ok {
		delete(values, claudeAgentID)
		p.AgentPreferences = encodeAgentPreferences(values)
	}
	return p
}

// Parsing splits quoted arguments but never invokes a shell or expands text.
// Apply the same executable and argument limits as plugin declarations.
func parseAgentCommand(command string) ([]string, error) {
	args, err := shellquote.Split(command)
	if err != nil || !hostbridge.ValidAgentCommand(args) {
		return nil, errors.New("终端启动命令无效，请使用程序名或 /usr、/opt 下的绝对路径，并检查参数和引号")
	}
	return args, nil
}

// Only replace a fresh workbench launch. Sign-in, resume and account handoff
// must continue to use the adapter's exact program and arguments.
func (s *Server) agentForLaunch(p pluginApp, launch agentLaunch) (pluginApp, error) {
	if p.app.CLI == nil || launch.command != nil || launch.resume || len(launch.args) > 0 {
		return p, nil
	}
	s.mu.Lock()
	prefs := s.preferences.AgentPreferences
	s.mu.Unlock()
	override := prefs.values()[p.app.App].Command
	if override == "" {
		return p, nil
	}
	argv, err := parseAgentCommand(override)
	if err != nil {
		return p, err
	}
	cli := *p.app.CLI
	if p.standalone != nil && p.standalone.NPM != "" && argv[0] != cli.Command[0] {
		// A custom executable is never looked up inside the managed npm package.
		p.standalone = nil
	}
	cli.Command = argv
	p.app.CLI = &cli
	return p, nil
}
