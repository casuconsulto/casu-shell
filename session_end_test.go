package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// session-end hook: owned session + tx touched fires casu
// lifecycle session-end --session; inherited or untouched
// sessions never fire.
func TestSessionEndHook(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args.txt")
	fake := filepath.Join(dir, "fake-casu.sh")
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" >> "+record+"\n"), 0o755)
	t.Setenv("CASU_SHELL_CASU_CMD", fake)
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	t.Setenv("CASU_SHELL_LIFECYCLE", "")
	t.Setenv("CASU_SHELL_SESSION_END", "")
	t.Setenv("CASU_SHELL_SESSION_ID", "sess-test-1")

	mk := func(owned, touched bool) *shell {
		return &shell{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{},
			session: "sess-test-1", sessionOwned: owned, txTouched: touched,
			vars: map[string]string{}, funcs: map[string]node{},
			surfaced: map[string]bool{}}
	}
	mk(false, true).sessionEndHook(0) // inherited: no fire
	mk(true, false).sessionEndHook(0) // untouched: no fire
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("hook fired for inherited/untouched session")
	}
	mk(true, true).sessionEndHook(0)
	b, err := os.ReadFile(record)
	if err != nil || !strings.Contains(string(b),
		"lifecycle session-end --session sess-test-1") {
		t.Fatalf("hook did not fire correctly: %v %q", err, b)
	}
	mk(true, true).sessionEndHook(3)
	b, _ = os.ReadFile(record)
	if !strings.Contains(string(b), "--orphan") {
		t.Fatalf("nonzero exit must pass --orphan: %q", b)
	}
}
