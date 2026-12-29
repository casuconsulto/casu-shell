package main

import (
	"bytes"
	"encoding/json"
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
	sh.markOrientRun()
	sh4 := &shell{stderr: &errb}
	if sh4.maybeOrientPrompt("ls") {
		t.Fatal("prompt after orient run same session")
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

func TestOrientInjectStdout(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("x"), 0o644)
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	var out, errb bytes.Buffer
	sh := &shell{stdout: &out, stderr: &errb, doctor: "ok", tx: "open",
		orientInject: true}
	sh.ensureInit()
	// trivial first: no injection, not consumed
	if code := sh.runLine("echo hi"); code != 0 {
		t.Fatalf("echo exit %d", code)
	}
	if out.String() != "hi\n" {
		t.Fatalf("trivial output polluted: %q", out.String())
	}
	// first non-trivial: prompt prepended to stdout, stderr clean
	out.Reset()
	if code := sh.runLine("ls " + dir); code != 0 {
		t.Fatalf("ls exit %d stderr %q", code, errb.String())
	}
	if !strings.HasPrefix(out.String(), orientPrompt) ||
		!strings.Contains(out.String(), "alpha.txt") {
		t.Fatalf("stdout injection missing: %q", out.String())
	}
	if strings.Contains(errb.String(), "casu orient") {
		t.Fatalf("prompt leaked to stderr: %q", errb.String())
	}
	// same session: no repeat
	out.Reset()
	sh.runLine("ls " + dir)
	if strings.Contains(out.String(), "casu orient") {
		t.Fatalf("repeat injection: %q", out.String())
	}
	// showing still writes no marker
	if _, err := os.Stat(filepath.Join(dir, "marker")); err == nil {
		t.Fatal("marker written on inject, want only on run")
	}
	// recorded with mode
	log, _ := os.ReadFile(filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(string(log), `"mode":"stdout-inject"`) {
		t.Fatalf("inject not recorded: %s", log)
	}
}

func TestOrientInjectJSONEnvelope(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("x"), 0o644)
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	var out, errb bytes.Buffer
	sh := &shell{stdout: &out, stderr: &errb, doctor: "ok", tx: "open",
		orientInject: true}
	sh.ensureInit()
	// structured pipeline: valid json envelope, orient_prompt field
	if code := sh.runLine("ls " + dir + " | json"); code != 0 {
		t.Fatalf("ls|json exit %d stderr %q", code, errb.String())
	}
	var env struct {
		OrientPrompt string           `json:"orient_prompt"`
		Data         []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("envelope not valid json: %v %q", err, out.String())
	}
	if !strings.Contains(env.OrientPrompt, "run: casu orient") {
		t.Fatalf("orient_prompt field wrong: %q", env.OrientPrompt)
	}
	found := false
	for _, o := range env.Data {
		if o["name"] == "alpha.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("data lost in envelope: %q", out.String())
	}
	// after orient runs (marker), json is bare again
	sh.markOrientRun()
	out.Reset()
	sh2 := &shell{stdout: &out, stderr: &errb, orientInject: true}
	sh2.ensureInit()
	sh2.runLine("ls " + dir + " | json")
	var bare []map[string]any
	if err := json.Unmarshal(out.Bytes(), &bare); err != nil {
		t.Fatalf("post-orient json wrapped: %v %q", err, out.String())
	}
}

func TestOrientInjectInteractiveUnchanged(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	var out, errb bytes.Buffer
	// interactive: runLine never injects into stdout even if the
	// flag leaked on; stderr prompt path (maybeOrientPrompt) owns it
	sh := &shell{stdout: &out, stderr: &errb, interactive: true,
		orientInject: true}
	sh.ensureInit()
	sh.runLine("ls " + dir)
	if strings.Contains(out.String(), "casu orient") {
		t.Fatalf("interactive stdout polluted: %q", out.String())
	}
	if !sh.maybeOrientPrompt("ls") ||
		!strings.Contains(errb.String(), "run: casu orient") {
		t.Fatalf("interactive stderr prompt missing: %q", errb.String())
	}
}
