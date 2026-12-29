package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrientPromptRepeatsUntilRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	var errb bytes.Buffer
	sh := &shell{stderr: &errb, doctor: "ok", tx: "open"}
	// trivial commands neither trigger nor consume
	for _, line := range []string{"echo hi", "--help", "casu --help", "pwd", ""} {
		if sh.maybeOrientPrompt(line) {
			t.Fatalf("trivial %q triggered prompt", line)
		}
	}
	if !sh.maybeOrientPrompt("ls") {
		t.Fatal("first real command: prompt not shown")
	}
	if !strings.Contains(errb.String(), "run: casu orient") {
		t.Fatalf("prompt text missing: %q", errb.String())
	}
	// showing writes no marker
	if _, err := os.Stat(filepath.Join(dir, "marker")); err == nil {
		t.Fatal("marker written on show, want only on run")
	}
	// same session: no repeat
	if sh.maybeOrientPrompt("ls") {
		t.Fatal("repeat in same session")
	}
	// new session, orient still not run: repeats
	sh2 := &shell{stderr: &errb}
	if !sh2.maybeOrientPrompt("git status") {
		t.Fatal("new session before orient run: prompt must repeat")
	}
	// casu orient itself: no prompt
	sh3 := &shell{stderr: &errb}
	if sh3.maybeOrientPrompt("casu orient") {
		t.Fatal("prompt before casu orient itself")
	}
	// marker only when orient actually runs
	markOrientRun()
	sh4 := &shell{stderr: &errb}
	if sh4.maybeOrientPrompt("ls") {
		t.Fatal("prompt after orient run same day")
	}
	// recorded
	log, _ := os.ReadFile(filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(string(log), "orient-prompt") {
		t.Fatalf("not recorded: %s", log)
	}
	// dismissible
	t.Setenv("CASU_SHELL_ORIENT", "0")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker2"))
	sh5 := &shell{stderr: &errb}
	if sh5.maybeOrientPrompt("ls") {
		t.Fatal("dismissed prompt shown")
	}
}

func TestOrientRunDetection(t *testing.T) {
	for _, args := range [][]string{
		{"casu", "orient"},
		{"/home/hatch/.local/bin/casu", "orient", "--task", "x"},
		{"node", "/home/hatch/workspace/casu/src/casu.js", "orient"},
	} {
		if !isOrientRun(args) {
			t.Fatalf("not detected: %v", args)
		}
	}
	for _, args := range [][]string{
		{"casu", "--help"}, {"casu", "doctor"}, {"echo", "casu orient"}, {},
	} {
		if isOrientRun(args) {
			t.Fatalf("false positive: %v", args)
		}
	}
}
