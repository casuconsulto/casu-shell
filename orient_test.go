package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrientPromptOnceAndDismissible(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	var errb bytes.Buffer
	sh := &shell{stderr: &errb, doctor: "ok", tx: "open"}
	if !sh.maybeOrientPrompt() {
		t.Fatal("first prompt not shown")
	}
	if !strings.Contains(errb.String(), "run: casu orient") {
		t.Fatalf("prompt text missing: %q", errb.String())
	}
	// second command same session: no repeat
	if sh.maybeOrientPrompt() {
		t.Fatal("repeat in same session")
	}
	// new session same day: marker suppresses
	sh2 := &shell{stderr: &errb}
	if sh2.maybeOrientPrompt() {
		t.Fatal("repeat same day")
	}
	// recorded
	log, _ := os.ReadFile(filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(string(log), "orient-prompt") {
		t.Fatalf("not recorded: %s", log)
	}
	// dismissible
	t.Setenv("CASU_SHELL_ORIENT", "0")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker2"))
	sh3 := &shell{stderr: &errb}
	if sh3.maybeOrientPrompt() {
		t.Fatal("dismissed prompt shown")
	}
}
