package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/egress"
)

// hostEgressGuard decides whether commands may start: only while the egress
// protection is installed, matches the capability table's whitelist and
// was seen to block a marked program. Elsewhere than Windows there is no
// protection and nothing is refused for it.
func (s *Server) hostEgressGuard() *egress.Guard {
	s.egressGuardOnce.Do(func() {
		s.egressGuard = &egress.Guard{Backend: newEgressBackend(), Whitelist: func() egress.Whitelist {
			table := s.hostCapabilityStore().read()
			return egress.Whitelist{Ports: table.Ports, Hosts: table.LANHosts}
		}}
	})
	return s.egressGuard
}

// watchEgress checks the protection at start and every ten minutes while
// the tools run, and keeps Cage's own folder out of reach of commands.
func (s *Server) watchEgress(ctx context.Context) {
	guard := s.hostEgressGuard()
	if guard.Backend == nil {
		return
	}
	s.protectProfile()
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			status := guard.Refresh()
			if status.State != egress.StateOK {
				diagnostics.Log("warn", "host-tools", "egress protection state="+string(status.State))
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// protectProfile denies programs started for Claude any access to Cage's
// profile, unless a shared project lies inside it (those must stay
// reachable).
func (s *Server) protectProfile() {
	profile := filepath.Clean(s.profile)
	for _, dir := range s.hostToolDirs() {
		rel, err := filepath.Rel(profile, filepath.Clean(dir))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			diagnostics.Log("warn", "host-tools", "a shared project is inside the profile; its folder is not protected from commands")
			return
		}
	}
	if err := egress.ProtectDir(profile); err != nil {
		diagnostics.Log("warn", "host-tools", "protect profile: "+err.Error())
	}
}

// hostEgressView is the protection's state as the settings page shows it.
type hostEgressView struct {
	egress.Status
	Supported bool `json:"supported"`
	// Message is the outcome of the last installation, when it failed.
	Message string `json:"message,omitempty"`
}

func (s *Server) hostEgressView() hostEgressView {
	guard := s.hostEgressGuard()
	view := hostEgressView{Status: guard.Status(), Supported: guard.Backend != nil}
	s.mu.Lock()
	view.Message = s.egressMessage
	s.mu.Unlock()
	return view
}

// installHostEgress installs the protection for the current whitelist,
// asking the user for administrator rights.
func (s *Server) installHostEgress() {
	_, err := s.hostEgressGuard().Install()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.egressMessage = ""
	if err != nil {
		s.egressMessage = "安装出网保护没有完成：" + err.Error()
	}
}
