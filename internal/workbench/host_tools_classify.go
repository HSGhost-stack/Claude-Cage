package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"

	"github.com/Lee-xeo/Claude-Cage/internal/cmdclass"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

// analyzeHostCommand finds what a command Claude asks to run needs. A
// PowerShell command is parsed by PowerShell itself (never run) and each
// program and cmdlet it calls is classified; cmd and POSIX shell commands
// are split conservatively. Anything that cannot be followed comes back as
// unrecognised, which the table refuses.
func (s *Server) analyzeHostCommand(ctx context.Context, request hostbridge.CommandRequest) cmdclass.Result {
	table := s.hostCapabilityStore().read()
	env := cmdclass.Env{Windows: runtime.GOOS == "windows", Dir: request.Dir, Ports: table.Ports, Hosts: table.LANHosts, Assigned: table.Assigned}
	for _, dir := range s.hostToolDirs() {
		env.Roots = append(env.Roots, dir)
		if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
			env.Roots = append(env.Roots, real)
		}
	}
	kind, program, err := hostbridge.ShellKind(request.Shell)
	if err != nil {
		return cmdclass.Unknown(request.Command, err.Error())
	}
	switch kind {
	case "powershell":
		ast, err := s.psParser(program).Parse(ctx, request.Command)
		var parseErr *cmdclass.ParseError
		switch {
		case errors.As(err, &parseErr):
			return cmdclass.Unknown(request.Command, parseErr.Error())
		case err != nil:
			return cmdclass.Unknown(request.Command, "无法解析命令："+err.Error())
		}
		return cmdclass.ClassifyPowerShell(ast, env)
	case "cmd":
		return cmdclass.ClassifyCmd(request.Command, env)
	case "bash":
		if env.Windows {
			env.MapPath = paths.FromGitBash
		}
		return cmdclass.ClassifyBash(request.Command, env)
	}
	return cmdclass.Unknown(request.Command, "这个 Shell 的命令无法逐条检查，请改用 bash、sh 或 zsh")
}

// psParser is the parser for one PowerShell program, started on first use
// and kept.
func (s *Server) psParser(program string) *cmdclass.Parser {
	s.psParsersMu.Lock()
	defer s.psParsersMu.Unlock()
	if s.psParsers == nil {
		s.psParsers = map[string]*cmdclass.Parser{}
	}
	parser := s.psParsers[program]
	if parser == nil {
		parser = &cmdclass.Parser{Program: program, Prepare: host.HideCommandWindow}
		s.psParsers[program] = parser
	}
	return parser
}

func (s *Server) closePSParsers() {
	s.psParsersMu.Lock()
	defer s.psParsersMu.Unlock()
	for _, parser := range s.psParsers {
		parser.Close()
	}
	s.psParsers = nil
}
