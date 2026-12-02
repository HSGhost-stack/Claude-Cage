//go:build windows

package workbench

import (
	"os/exec"
	"syscall"

	"github.com/Lee-xeo/Claude-Cage/internal/egress"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

func newEgressBackend() egress.Backend { return &egress.Windows{} }

// prepareHostCommand starts every command under a marked token, which every
// program it starts inherits. A run without network access carries the
// egress marker the filters block; one the user approved for network access
// carries only the command marker, so it still cannot reach Cage's folder
// or the elevated helper. marked says the filters apply to this run.
func (s *Server) prepareHostCommand(cmd *exec.Cmd, grant hostbridge.RunGrant) (bool, error) {
	backend, ok := s.hostEgressGuard().Backend.(*egress.Windows)
	if !ok {
		return false, nil
	}
	token, err := backend.Token(grant.Network)
	if err != nil {
		return false, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Token = syscall.Token(token)
	return !grant.Network, nil
}
