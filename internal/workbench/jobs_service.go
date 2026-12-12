package workbench

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

func (s *Server) busy() bool { return s.jobs.snapshot().Running }

// Completion can race the short background status probes even when no job is
// running. Wait briefly for those probes instead of rejecting a user's click.
// Callers still recheck readiness and network evidence under the acquired lock.
func (s *Server) lockCompletion(parent context.Context) error {
	ctx, cancel := context.WithTimeoutCause(parent, 15*time.Second, errors.New("后台检查仍在进行，尚未进入工作台，请稍后重试；持续出现时请导出诊断包"))
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if s.busy() {
			return errJobBusy
		}
		if s.op.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return context.Cause(ctx)
}

// submitJob keeps network intent and account policy in the workbench. The
// manager owns admission, execution, cancellation and published job state.
func (s *Server) submitJob(kind string, run func() error) (Job, error) {
	return s.submitJobWithInitiator(jobInitiatorDesktop, kind, run)
}

func (s *Server) submitJobWithInitiator(initiator, kind string, run func() error) (Job, error) {
	return s.submitJobWithInitiatorTarget(initiator, kind, "", run)
}

func (s *Server) submitJobWithInitiatorTarget(initiator, kind, target string, run func() error) (Job, error) {
	agentInstall := initiator == jobInitiatorAgent && (kind == "guest-install" || kind == "start" && s.localVMStorage() && !s.limaEnvironmentPrepared())
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return Job{}, errJobsClosed
	}
	if s.storageRecoveryError != "" && kind != "storage-recovery" && kind != "device-reset" {
		err := fmt.Errorf("环境存储待恢复，请在设置中恢复后继续。%s", s.storageRecoveryError)
		s.mu.Unlock()
		return Job{}, err
	}
	var afterSuccess func() error
	if kind == "logout" {
		kind = "stop"
		afterSuccess = func() error { return s.account.lockAccess(true) }
	}
	intentFailed := false
	// Only a targeted plugin package task can overlap a built-in desktop
	// session. The job manager still serializes package tasks. VM operations
	// and account registry writes need the exclusive lock as before.
	var lock sync.Locker = &s.op
	if concurrentDesktopPackage(kind, target) {
		lock = s.op.RLocker()
	} else if kind == "stop" {
		s.desktopSessions.cancelRunningBy(initiator)
	} else if s.desktopSessions.snapshot().Running {
		s.mu.Unlock()
		return Job{}, errJobBusy
	}
	job, err := s.jobs.submitWithInitiatorTarget(lock, kind, target, initiator, s.safety.pauseVersion, func() error {
		if kind == "safety" || (kind == "start" || kind == "restore") {
			if err := s.saveNetworkIntentLocked(false); err != nil {
				intentFailed = true
				return err
			}
		}
		if s.monitorCancel != nil {
			s.monitorCancel()
		}
		return nil
	}, afterSuccess, run)
	if err == nil && agentInstall {
		// A window opened after admission may follow this job. Its polls must
		// not take the Agent's lease, including while the Agent handles a retry.
		s.releaseDesktopOnboardingLocked()
	}
	s.mu.Unlock()
	if intentFailed {
		_ = s.closeProxyGate("网络恢复意图无法保存，外网保持关闭")
	}
	return job, err
}

func (s *Server) setMessage(message string) { s.jobs.execution().message(message) }

func (s *Server) operationContext() context.Context {
	execution := s.jobs.execution()
	if execution.id != "" {
		return execution.ctx
	}
	return s.lifetimeContext()
}

func concurrentDesktopPackage(kind, target string) bool {
	return target != "" && (kind == "desktop-app-install" || kind == "desktop-app-update" || kind == "desktop-app-remove")
}

func (s *Server) findJob(id string) (Job, bool) {
	if job, ok := s.jobs.find(id); ok {
		return job, true
	}
	return s.desktopSessions.find(id)
}

// Keep the usual global job when idle. During an unrelated plugin install
// the built-in display service has its own progress, log and cancellation.
// The default and numbered windows share one guest preparation unit.
func (s *Server) submitDesktopSession(initiator, kind string, run func(*jobExecution) error) (Job, error) {
	job, err := s.submitJobWithInitiator(initiator, kind, func() error { return run(s.jobs.execution()) })
	if !errors.Is(err, errJobBusy) {
		return job, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.jobs.snapshot()
	if s.closing || s.storageRecoveryError != "" || !active.Running || !concurrentDesktopPackage(active.Kind, active.Target) {
		return job, err
	}
	return s.desktopSessions.submitWithInitiator(s.op.RLocker(), kind, initiator, s.safety.pauseVersion, nil, nil, func() error {
		return run(s.desktopSessions.execution())
	})
}
