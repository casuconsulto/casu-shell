package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVetoOrientReceiptPreventsCommand(t *testing.T) {
	sh, out, _ := testShell(t, "ok", "open")
	dir := t.TempDir()
	// no orient receipt in this session
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "no-marker"))
	target := filepath.Join(dir, "made.txt")
	code := sh.runLine("touch " + target)
	if code != 126 {
		t.Fatalf("code=%d stdout=%q", code, out.String())
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("denied command executed: file created")
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &env); err != nil {
		t.Fatalf("stdout not structured envelope: %v %q", err, out.String())
	}
	if env["decision"] != "deny" || env["binding"] != "global.orient-receipt" ||
		env["exit"] != float64(126) ||
		!strings.Contains(env["remedy"].(string), "casu orient") {
		t.Fatalf("envelope: %v", env)
	}
	log, _ := os.ReadFile(os.Getenv("CASU_SHELL_LOG"))
	for _, want := range []string{`"decision":"deny"`, `"binding":"global.orient-receipt"`,
		`"hook":"exec.pre"`, `"verdict":"refused"`} {
		if !strings.Contains(string(log), want) {
			t.Errorf("record missing %q: %s", want, log)
		}
	}
	// remedy followed: receipt present, same command allowed
	os.WriteFile(filepath.Join(dir, "no-marker"), []byte("ok\n"), 0o600)
	out.Reset()
	if code := sh.runLine("touch " + target); code != 0 {
		t.Fatalf("after orient receipt code=%d stdout=%q", code, out.String())
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("allowed command did not execute")
	}
}

func TestVetoDestructiveDoctorUnknown(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "open")
	dir := t.TempDir()
	target := filepath.Join(dir, "keep.txt")
	os.WriteFile(target, []byte("x"), 0o644)
	if code := sh.runLine("rm " + target); code != 126 {
		t.Fatalf("code=%d stdout=%q", code, out.String())
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("denied rm executed")
	}
	if !strings.Contains(out.String(), `"binding":"global.destructive-verify"`) {
		t.Fatalf("envelope: %q", out.String())
	}
}

func TestVetoRedirectTargetUntouched(t *testing.T) {
	sh, out, _ := testShell(t, "red", "open")
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")
	os.WriteFile(target, []byte("original\n"), 0o644)
	if code := sh.runLine("echo hi > " + target); code != 126 {
		t.Fatalf("code=%d", code)
	}
	b, _ := os.ReadFile(target)
	if string(b) != "original\n" {
		t.Fatalf("redirect target touched by denied command: %q", b)
	}
	if !strings.Contains(out.String(), `"decision":"deny"`) {
		t.Fatalf("envelope not on stdout: %q", out.String())
	}
}

func TestVetoAllowReadAndValidWrite(t *testing.T) {
	sh, out, _ := testShell(t, "ok", "open")
	if v := evaluateVeto(sh.table, "read", []string{"ls"}, "red", "none", false); v != nil {
		t.Fatalf("read vetoed: %+v", v)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "ok.txt")
	if code := sh.runLine("touch " + target); code != 0 {
		t.Fatalf("valid write code=%d stdout=%q", code, out.String())
	}
	if strings.Contains(out.String(), "deny") {
		t.Fatalf("allow surfaced veto text: %q", out.String())
	}
}

func TestVetoTransitionTableEnvelope(t *testing.T) {
	// doctor ok + orient receipt, but tx closed: git-push invalid
	sh, out, _ := testShell(t, "ok", "closed")
	if code := sh.runLine("git push origin main"); code != 126 {
		t.Fatalf("code=%d", code)
	}
	for _, want := range []string{`"binding":"transition.git-push"`,
		"invalid transition", `"doc":"kb/git.md"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("envelope missing %q: %q", want, out.String())
		}
	}
}

func TestTransitionBindingsEquivalenceAllCombos(t *testing.T) {
	var table transitionTable
	if err := json.Unmarshal([]byte(fallbackTableJSON), &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Bindings) != 7 {
		t.Fatalf("bindings=%d want 7", len(table.Bindings))
	}
	oldValid := func(cls, doctor, tx string) bool {
		switch cls {
		case "read":
			return true
		case "write":
			return doctor != "red"
		default:
			return doctor == "ok" && tx == "open"
		}
	}
	n := 0
	for cls := range table.Classes {
		for _, doctor := range []string{"ok", "unknown", "red"} {
			for _, tx := range []string{"open", "closed"} {
				ok, _ := table.validate(cls, doctor, tx)
				if ok != oldValid(cls, doctor, tx) {
					t.Errorf("%s/%s/%s valid=%v want %v", cls, doctor, tx, ok, oldValid(cls, doctor, tx))
				}
				n++
			}
		}
	}
	if n != 42 {
		t.Fatalf("combos=%d want 42", n)
	}
}
