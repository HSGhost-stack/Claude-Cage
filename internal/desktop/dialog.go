package desktop

import (
	"strings"
	"sync"
	"time"
)

// clickGuardDelay is how long after the dialog appears a click is ignored,
// so one meant for whatever was under the pointer does not answer it.
const clickGuardDelay = 500 * time.Millisecond

// clickGuard ignores clicks until the dialog has been on screen a while.
type clickGuard struct {
	mu      sync.Mutex
	shownAt time.Time
}

func (g *clickGuard) shown(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.shownAt = now
}

// accept says whether a click at now may answer the dialog.
func (g *clickGuard) accept(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.shownAt.IsZero() && now.Sub(g.shownAt) >= clickGuardDelay
}

// dialogButton is one answer the dialog offers.
type dialogButton struct {
	label string
	scope Scope
}

// dialogButtons are the answers, left to right: the refusal first, so a
// click aimed at where "allow" usually is cannot land on it by habit. The
// labels have no "&", so no key chooses one.
func dialogButtons(q Question) []dialogButton {
	buttons := []dialogButton{{denyLabel, Deny}, {onceLabel, Once}}
	if !q.NoAlways {
		buttons = append(buttons, dialogButton{alwaysLabel, Always})
	}
	return buttons
}

// dialogLayout places the dialog's parts, in pixels at the given scale
// (1 at 96 DPI).
type dialogLayout struct {
	width, height         int
	textX, textY          int
	textWidth, textHeight int
	buttonY               int
	buttonWidth           int
	buttonHeight          int
	buttonX               []int
}

func layoutDialog(scale float64, buttons int, message string) dialogLayout {
	px := func(v float64) int { return int(v*scale + 0.5) }
	lines := strings.Count(message, "\n") + 1
	textHeight := min(max(lines, 6), 18) * 20
	l := dialogLayout{
		width:        px(600),
		textX:        px(16),
		textY:        px(16),
		textWidth:    px(568),
		textHeight:   px(float64(textHeight)),
		buttonWidth:  px(120),
		buttonHeight: px(34),
	}
	l.buttonY = l.textY + l.textHeight + px(16)
	l.height = l.buttonY + l.buttonHeight + px(16)
	gap := px(12)
	x := l.width - px(16) - buttons*l.buttonWidth - (buttons-1)*gap
	for range buttons {
		l.buttonX = append(l.buttonX, x)
		x += l.buttonWidth + gap
	}
	return l
}

// windowsText turns line ends into what a Windows edit control shows as
// new lines.
func windowsText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\n", "\r\n")
}
