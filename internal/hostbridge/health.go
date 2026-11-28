package hostbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// The segments of the way from a client in the environment to a command
// here, numbered as the client sees them in order.
const (
	// SegmentRelay is the relay and endpoint the clients in the environment
	// are configured with, and the port they reach.
	SegmentRelay = 1
	// SegmentForward is the SSH forward from that port to the bridge.
	SegmentForward = 2
	// SegmentBridge is the bridge on this computer.
	SegmentBridge = 3
	// SegmentProcess is starting a program on this computer.
	SegmentProcess = 4
)

// HealthPath is where a client checks, with the bridge's token, that the
// bridge answers and can start a program. It runs nothing the client chose
// and its answer says nothing about this computer.
const HealthPath = "/health"

// Health is the bridge's answer at HealthPath.
type Health struct {
	OK bool `json:"ok"`
	// Segment is the first one that failed, when OK is false.
	Segment int `json:"segment,omitempty"`
}

// healthCacheFor is how long a program start that worked is trusted, so
// frequent checks do not start a program each time.
const healthCacheFor = 10 * time.Second

type healthCheck struct {
	probe func(context.Context) error

	mu      sync.Mutex
	checked time.Time
}

func (h *healthCheck) report(ctx context.Context) Health {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.checked.IsZero() && time.Since(h.checked) < healthCacheFor {
		return Health{OK: true}
	}
	probe := h.probe
	if probe == nil {
		probe = probeProcess
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if probe(ctx) != nil {
		h.checked = time.Time{}
		return Health{Segment: SegmentProcess}
	}
	h.checked = time.Now()
	return Health{OK: true}
}

func (h *healthCheck) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(h.report(r.Context()))
}

// probeProcess starts the plainest program the shell offers and waits for it.
func probeProcess(ctx context.Context) error {
	cmd, err := shellCommand("exit 0", probeShell)
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		return err
	case <-ctx.Done():
		killTree(cmd)
		<-done
		return ctx.Err()
	}
}
