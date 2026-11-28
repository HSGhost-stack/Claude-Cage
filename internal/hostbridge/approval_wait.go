package hostbridge

import (
	"context"
	"fmt"
	"time"
)

// HandOffAfter is the longest a call is held while the user decides. Callers
// give up on a call after about a minute, so past this the call returns a
// job id and the answer, then the outcome, is read with command_job.
const HandOffAfter = 50 * time.Second

// handOffAfter is HandOffAfter, shortened by tests.
var handOffAfter = HandOffAfter

type holdKey struct{}

// HoldCaller is called by an approval function once a request has to wait
// for the user. hold is how much longer the caller may be kept waiting; 0
// hands the caller a job id at once. The approval itself goes on. Outside a
// call that can be handed off it does nothing.
func HoldCaller(ctx context.Context, hold time.Duration) {
	holds, _ := ctx.Value(holdKey{}).(chan time.Duration)
	if holds == nil {
		return
	}
	select {
	case holds <- max(hold, 0):
	default:
	}
}

// pendingApproval is an approval running apart from the call that asked
// for it, so it can outlive that call.
type pendingApproval struct {
	done   chan struct{}
	err    error
	cancel context.CancelFunc
	holds  chan time.Duration
}

// startApproval runs approve in the background. It keeps ctx's values but
// not its end: await ends it if the caller leaves first, a job once the
// caller has been handed off.
func startApproval(ctx context.Context, approve func(context.Context) error) *pendingApproval {
	actx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	p := &pendingApproval{done: make(chan struct{}), cancel: cancel, holds: make(chan time.Duration, 4)}
	actx = context.WithValue(actx, holdKey{}, p.holds)
	go func() {
		defer close(p.done)
		p.err = approve(actx)
	}()
	return p
}

// await waits for the answer for at most limit, shortened by HoldCaller;
// limit 0 waits as long as the approval takes. answered is false when the
// caller should be handed a job id instead; the approval then goes on. When
// ctx ends first the approval is ended too, as nobody would read it.
func (p *pendingApproval) await(ctx context.Context, limit time.Duration) (answered bool, err error) {
	var expired <-chan time.Time
	var deadline time.Time
	var timer *time.Timer
	if limit > 0 {
		deadline = time.Now().Add(limit)
		timer = time.NewTimer(limit)
		defer timer.Stop()
		expired = timer.C
	}
	for {
		select {
		case <-p.done:
			return true, p.err
		case hold := <-p.holds:
			if timer == nil {
				continue
			}
			if next := time.Now().Add(hold); next.Before(deadline) {
				deadline = next
				timer.Reset(time.Until(next))
			}
		case <-expired:
			select {
			case <-p.done:
				return true, p.err
			default:
				return false, nil
			}
		case <-ctx.Done():
			p.cancel()
			<-p.done
			return true, ctx.Err()
		}
	}
}

// awaitingMessage tells the caller where the answer will be.
func awaitingMessage(job string) string {
	return fmt.Sprintf("等待用户在电脑上确认中，任务号 %s。用户确认后会自动执行；用 command_job 读取结果（可设置 wait_seconds 等待）。未确认前不会执行任何操作。", job)
}
