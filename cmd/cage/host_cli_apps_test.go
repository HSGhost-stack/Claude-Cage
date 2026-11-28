package main

import (
	"slices"
	"testing"
)

// `cage --app <app> ...` reaches a plugin app whatever Claude's accounts
// are called; `--app` alone is not a command.
func TestCageArgsAcceptsAnApp(t *testing.T) {
	command, named, err := cageArgs([]string{"--app", "example", "work", "-p", "hi"})
	if err != nil || !named || !slices.Equal(command, []string{"--app", "example", "work", "-p", "hi"}) {
		t.Fatalf("%v %v %v", command, named, err)
	}
	if _, _, err := cageArgs([]string{"--app"}); err == nil {
		t.Fatal("--app without an app was accepted")
	}
	// A plain name still goes to the server, which tries Claude first.
	if _, named, err := cageArgs([]string{"example"}); err != nil || !named {
		t.Fatalf("plain name: %v %v", named, err)
	}
}
