package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/sylvinus/agent-vm/internal/accounts"
)

// Item 7: `cage <app> [account] [args...]` and `cage --app <app> ...`. A
// Claude account's name always comes first: only a name no Claude account
// has reaches an app, and `--app`, which cannot be an account name, reaches
// it whatever the accounts are called. No word becomes reserved.

// hostCLIApp is the app a terminal request names, if it names one.
func (s *Server) hostCLIApp(in hostCLIRequest) (pluginApp, bool) {
	if in.App != "" {
		p, _ := s.pluginAppByCommand(in.App)
		return p, true // an unknown app is reported by hostCLIStartApp
	}
	if in.Action != "run-by-name" || in.Name == "" || in.Account != "" {
		return pluginApp{}, false
	}
	if list, err := s.cliAccountRoster(); err == nil {
		if _, err := list.byCLIName(in.Name); err == nil {
			return pluginApp{}, false
		}
	}
	return s.pluginAppByCommand(in.Name)
}

// pickAppAccount chooses the account for `cage <app>` without a name, by
// the app's scheduling, as Claude picks for new work.
func pickAppAccount(list appAccountList, scope string, now time.Time) string {
	candidates := make([]accounts.Candidate, len(list.Accounts))
	for i, a := range list.Accounts {
		candidates[i] = accounts.Candidate{ID: a.ID, Enabled: a.Enabled, Ready: a.Status == "ready", Windows: a.Windows, Scope: scope}
	}
	return accounts.Pick(candidates, list.Scheduling.Mode, list.LastPick, "", now)
}

// appCLIAccount resolves the account a terminal request names: its first
// argument when that is one of the app's accounts, otherwise the pick.
func (s *Server) appCLIAccount(p pluginApp, args []string) (appAccountRecord, []string, error) {
	s.appAccounts.mu.Lock()
	list, err := s.loadAppAccounts(p.app.App)
	s.appAccounts.mu.Unlock()
	if err != nil {
		return appAccountRecord{}, nil, err
	}
	if len(list.Accounts) == 0 {
		return appAccountRecord{}, nil, fmt.Errorf("%s 还没有账号，请先在工作台添加", p.app.Title)
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, err := resolveAppAccount(list, args[0])
		if err != nil {
			return appAccountRecord{}, nil, fmt.Errorf("%s：%w", p.app.Title, err)
		}
		return *list.find(id), args[1:], nil
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	id := pickAppAccount(list, "", time.Now())
	if id == "" {
		return appAccountRecord{}, nil, fmt.Errorf("%s 没有可自动分配的账号，请指定账号", p.app.Title)
	}
	if err := s.changeAppAccounts(p.app.App, func(l *appAccountList) error { l.LastPick = id; return nil }); err != nil {
		return appAccountRecord{}, nil, err
	}
	return *list.find(id), args, nil
}

func appAccountTitle(a appAccountRecord) string {
	switch {
	case a.Name != "":
		return a.Name
	case a.Label != "":
		return a.Label
	}
	return fmt.Sprintf("#%d", a.Number)
}

// hostCLIStartApp opens the account: a desktop app's own window in the
// workbench (done is true: nothing runs here), or the app's terminal
// program in this terminal.
func (s *Server) hostCLIStartApp(ctx context.Context, c *hostCLIConn, in hostCLIRequest, p pluginApp) (*hostCLIProcess, bool, error) {
	if p.app.App == "" {
		return nil, false, fmt.Errorf("没有命令为 %s 的应用", in.App)
	}
	if p.problem != "" {
		return nil, false, errors.New(p.problem)
	}
	s.startAppAccountMonitor()
	account, args, err := s.appCLIAccount(p, in.Args)
	if err != nil {
		return nil, false, err
	}
	if p.app.CLI == nil {
		target, err := s.appAccountDesktopTarget(p, account.ID)
		if err != nil {
			return nil, false, err
		}
		if len(args) > 0 {
			return nil, false, fmt.Errorf("%s 只有桌面应用，不接受参数", p.app.Title)
		}
		if _, _, err := s.desktopAppOps.start(s, target, "start", func(ctx context.Context) error {
			return s.runDesktopAppSession(ctx, target, "start")
		}); err != nil {
			return nil, false, err
		}
		_, err = fmt.Fprintf(hostCLIOutput{c, 'o'}, "已在工作台打开 %s 的账号 %s。\n", p.app.Title, appAccountTitle(account))
		return nil, true, err
	}
	if err := s.lockCompletion(ctx); err != nil {
		return nil, false, err
	}
	defer s.op.Unlock()
	s.mu.Lock()
	ready := s.ready && !s.closing
	s.mu.Unlock()
	if !ready || s.busy() {
		return nil, false, errTerminalNotReady
	}
	if in.TTY {
		if err := s.terminals.canStart(); err != nil {
			return nil, false, err
		}
	}
	use := &hostCLIUse{}
	cwd, project := "", ""
	if in.Directory != "" {
		if !filepath.IsAbs(in.Directory) {
			return nil, false, errors.New("请选择绝对项目路径")
		}
		dir, err := validateWorkspace(in.Directory, s.profile)
		if err != nil {
			return nil, false, err
		}
		groups, err := s.projectGroups()
		if err != nil {
			return nil, false, err
		}
		if _, project = sharedRoot(runProjects{Groups: groups}, dir); project == "" {
			if err := s.shareCLIProject(ctx, dir); err != nil {
				return nil, false, err
			}
			project = dir
		} else if _, err := s.connectProject(project, false); err != nil {
			return nil, false, err
		}
		cwd = guestPath(dir)
		use.workspace = project
		if use.folders, err = s.projectFolders(project); err != nil {
			return nil, false, err
		}
	}
	if err := s.prepareAppAccountHome(ctx, p, account.ID); err != nil {
		return nil, false, err
	}
	home, err := s.linuxTemplate(appAccountHome(p.app.App, account.ID))
	if err != nil {
		return nil, false, err
	}
	command := append(append([]string{}, p.app.CLI.Command...), args...)
	script := appAccountTerminalScript(p, home, cwd, command)
	if !in.TTY {
		script = "exec " + shellescape.QuoteCommand([]string{"/usr/bin/python3", "-I", "-c", mobileSupervisor, "/", "/bin/sh", "-c", script})
	}
	proc := &hostCLIProcess{use: use}
	run, flag := s.lifetimeContext(), "-tt"
	if !in.TTY {
		run, use.cancel = context.WithCancel(ctx)
		flag = "-T"
	}
	s.registerCLIUse(use)
	proc.cmd = s.sshCommand(run, flag, s.sshTarget(), "--", script)
	s.account.mu.Lock()
	if !s.mobileAuthorized(ctx) {
		err = errMobileLocked
	} else if in.TTY {
		cols, rows := in.Cols, in.Rows
		if !hostCLISize(cols, rows) {
			cols, rows = 100, 30
		}
		proc.session, err = s.terminals.startReplacing(terminalRequest{hostInput: true}, proc.cmd, project, "shell", claudeSelection{},
			func() { s.releaseCLIProcess(use) }, func() (terminalPTY, error) { return startTerminal(proc.cmd, cols, rows) })
	} else {
		proc.cmd.Stdout = &hostCLIPipeOutput{conn: c}
		proc.cmd.Stderr = hostCLIOutput{c, 'e'}
		var stdin io.WriteCloser
		if stdin, err = proc.cmd.StdinPipe(); err == nil {
			proc.stdin = stdin
			err = proc.cmd.Start()
		}
	}
	s.account.mu.Unlock()
	if err != nil {
		if proc.stdin != nil {
			_ = proc.stdin.Close()
		}
		if use.cancel != nil {
			use.cancel()
		}
		s.releaseCLIUse(use)
		return nil, false, err
	}
	if use.cancel == nil {
		use.cancel = func() {}
	}
	return proc, false, nil
}
