package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// receipt scope is the session/agent instance, not the day: session
// A oriented does not orient session B (subagent fresh each).
func TestOrientReceiptPerSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", "")
	t.Setenv("CASU_SHELL_ORIENT_SESSION_DIR", filepath.Join(dir, "sessions"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")

	// session A runs casu orient: receipt written for A only
	shA, outA, _ := testShell(t, "ok", "open")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", "")
	t.Setenv("CASU_SHELL_ORIENT_SESSION_DIR", filepath.Join(dir, "sessions"))
	t.Setenv("CASU_SHELL_SESSION_ID", "agent-a")
	shA.orientInject = true
	shA.ensureInit()
	shA.markOrientRun()
	if !orientReceiptDone("agent-a") {
		t.Fatal("session A receipt missing")
	}
	if orientReceiptDone("agent-b") {
		t.Fatal("session B inherited session A receipt")
	}
	// A: read not injected, state-changing allowed
	targetA := filepath.Join(dir, "a.txt")
	if code := shA.runLine("touch " + targetA); code != 0 {
		t.Fatalf("session A write code=%d out=%q", code, outA.String())
	}

	// session B (fresh agent instance): read gets injection,
	// state-changing vetoed, despite A oriented same day
	shB, outB, errB := testShell(t, "ok", "open")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", "")
	t.Setenv("CASU_SHELL_ORIENT_SESSION_DIR", filepath.Join(dir, "sessions"))
	t.Setenv("CASU_SHELL_SESSION_ID", "agent-b")
	shB.orientInject = true
	shB.ensureInit()
	if code := shB.runLine("ls " + dir); code != 0 {
		t.Fatalf("session B read code=%d", code)
	}
	if !strings.HasPrefix(outB.String(), orientPrompt) {
		t.Fatalf("session B read: orient injection missing: %q", outB.String())
	}
	targetB := filepath.Join(dir, "b.txt")
	outB.Reset()
	if code := shB.runLine("touch " + targetB); code != 126 {
		t.Fatalf("session B write code=%d out=%q, want veto 126", code, outB.String())
	}
	if _, err := os.Stat(targetB); !os.IsNotExist(err) {
		t.Fatal("vetoed session B write executed")
	}
	if !strings.Contains(outB.String(), `"binding":"global.orient-receipt"`) ||
		!strings.Contains(outB.String(), `"session":"agent-b"`) {
		t.Fatalf("veto envelope: %q", outB.String())
	}

	// B runs casu orient in-session (fake casu on PATH): receipt
	// for B, retry allowed; a later shell invocation of the same
	// agent instance (same session id) stays oriented
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "casu"),
		[]byte("#!/bin/sh\necho oriented\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	outB.Reset()
	if code := shB.runLine("casu orient"); code != 0 {
		t.Fatalf("casu orient code=%d out=%q err=%q", code, outB.String(), errB.String())
	}
	if !orientReceiptDone("agent-b") {
		t.Fatal("session B receipt not written by casu orient run")
	}
	if code := shB.runLine("touch " + targetB); code != 0 {
		t.Fatalf("session B write after orient code=%d out=%q", code, outB.String())
	}
	shB2, outB2, _ := testShell(t, "ok", "open")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", "")
	t.Setenv("CASU_SHELL_ORIENT_SESSION_DIR", filepath.Join(dir, "sessions"))
	t.Setenv("CASU_SHELL_SESSION_ID", "agent-b")
	shB2.orientInject = true
	shB2.ensureInit()
	targetB2 := filepath.Join(dir, "b2.txt")
	if code := shB2.runLine("touch " + targetB2); code != 0 {
		t.Fatalf("same-session new shell write code=%d out=%q", code, outB2.String())
	}
	if strings.Contains(outB2.String(), "casu orient") {
		t.Fatalf("same-session new shell re-injected: %q", outB2.String())
	}
}

// no session env at all: each shell process generates its own id,
// so a new shell starts unoriented.
func TestOrientSessionGeneratedPerShell(t *testing.T) {
	t.Setenv("CASU_SHELL_SESSION_ID", "")
	t.Setenv("JARVIS_SESSION_ID", "")
	a, b := resolveSessionID(), resolveSessionID()
	if a == "" || a == b {
		t.Fatalf("generated session ids not unique: %q %q", a, b)
	}
	// runtime agent-instance id is the fallback identity
	t.Setenv("JARVIS_SESSION_ID", "agent-instance-1")
	if got := resolveSessionID(); got != "agent-instance-1" {
		t.Fatalf("JARVIS_SESSION_ID fallback: %q", got)
	}
	// explicit env wins over runtime id
	t.Setenv("CASU_SHELL_SESSION_ID", "explicit-1")
	if got := resolveSessionID(); got != "explicit-1" {
		t.Fatalf("explicit session env: %q", got)
	}
	// receipt path is hashed: traversal in session id stays in dir
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT_MARKER", "")
	t.Setenv("CASU_SHELL_ORIENT_SESSION_DIR", dir)
	p := orientReceiptPath("../../etc/passwd")
	if filepath.Dir(p) != dir {
		t.Fatalf("receipt path escapes session dir: %q", p)
	}
}
