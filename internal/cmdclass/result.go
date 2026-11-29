package cmdclass

import (
	"strings"
	"unicode/utf8"
)

// Part is one thing a command does: a program or cmdlet it calls, a file it
// reads or writes, an address it reaches.
type Part struct {
	// Text is the part of the command it comes from, shortened.
	Text string `json:"text"`
	// Capability is what the part needs.
	Capability Capability `json:"capability"`
	// Note says why, when the capability alone does not.
	Note string `json:"note,omitempty"`
}

// Result is what a command was found to do.
type Result struct {
	Parts []Part `json:"parts"`
}

func (r *Result) add(text string, capability Capability, note string) {
	text = shorten(text)
	for _, part := range r.Parts {
		if part.Text == text && part.Capability == capability && part.Note == note {
			return
		}
	}
	r.Parts = append(r.Parts, Part{Text: text, Capability: capability, Note: note})
}

// Capabilities are those the parts need, each once, in order.
func (r Result) Capabilities() []Capability {
	var out []Capability
	for _, part := range r.Parts {
		found := false
		for _, c := range out {
			found = found || c == part.Capability
		}
		if !found {
			out = append(out, part.Capability)
		}
	}
	return out
}

// Unknown is a result with a single part nobody could classify.
func Unknown(text, note string) Result {
	var r Result
	r.add(text, Unrecognized, note)
	return r
}

const partTextMax = 80

// shorten keeps the first line of text, cut to a length a dialog and an
// error message can show.
func shorten(text string) string {
	text = strings.TrimSpace(text)
	if line, _, found := strings.Cut(text, "\n"); found {
		text = strings.TrimSpace(line) + " …"
	}
	if utf8.RuneCountInString(text) > partTextMax {
		runes := []rune(text)
		text = string(runes[:partTextMax]) + "…"
	}
	return text
}
