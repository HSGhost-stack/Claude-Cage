package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/egress"
)

// SetupWindowsEgress is the interactive installer's unprivileged entry.
// Resolve the same configuration as desktop/windows/Backend.cs before UAC,
// which may run the privileged helper under a different administrator.
func SetupWindowsEgress(config string) error {
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		profile := filepath.Join(home, ".claude-cage")
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "client-only")); err == nil {
			profile = filepath.Join(profile, "client")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		config = filepath.Join(profile, "config.json")
	}
	absolute, err := filepath.Abs(config)
	if err != nil {
		return err
	}
	return setupProfileEgress(filepath.Dir(absolute), newEgressBackend())
}

func setupProfileEgress(profile string, backend egress.Backend) error {
	if backend == nil || !backend.Supported() {
		return errors.New("出网保护仅支持 Windows")
	}
	s := &Server{profile: profile}
	table, err := s.hostCapabilityStore().loadChecked()
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return fmt.Errorf("无法读取电脑操作设置，保留已有保护：%w", err)
	}
	if !fresh && table.Version != 1 {
		return errors.New("无法识别电脑操作设置，保留已有保护")
	}
	guard := egress.Guard{Backend: backend, Whitelist: func() egress.Whitelist {
		return egress.Whitelist{Ports: table.Ports, Hosts: table.LANHosts}
	}}
	status := guard.Refresh()
	if status.State == egress.StateOK {
		return nil
	}
	// Rules apply to the machine. An installer without a saved profile
	// cannot infer the intended policy of a different profile.
	if fresh && status.State != egress.StateMissing {
		return errors.New("未找到当前用户的电脑操作设置，保留已有保护")
	}
	status, err = guard.Install()
	if err != nil {
		return err
	}
	if status.State != egress.StateOK {
		return fmt.Errorf("出网保护安装后检查未通过：%s", status.State)
	}
	return nil
}
