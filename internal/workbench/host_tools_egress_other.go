//go:build !windows

package workbench

import (
	"os/exec"

	"github.com/Lee-xeo/Claude-Cage/internal/egress"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// There is no egress protection off Windows.
func newEgressBackend() egress.Backend { return nil }

func (s *Server) prepareHostCommand(*exec.Cmd, hostbridge.RunGrant) (bool, error) { return false, nil }
