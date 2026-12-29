package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStateRefreshRefusalAndConventions(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	conv := filepath.Join(dir, "conventions.json")
	os.WriteFile(state, []byte(`{"doctor":"ok","tx":"open"}`), 0o644)
	os.WriteFile(conv, []byte(`{"types":{"git":["- [gate] git-from-start: test gate (kb:conventions-git-ssh.md)"]}}`), 0o644)
	t.Setenv("CASU_SHELL_STATE_FILE", state)
	t.Setenv("CASU_SHELL_CONVENTIONS_FILE", conv)
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	marker := filepath.Join(dir, "orient-marker")
	os.WriteFile(marker, []byte("ok\n"), 0o600)
	t.Setenv("CASU_SHELL_ORIENT_MARKER", marker)
	t.Setenv("CASU_SHELL_ORIENT", "")
	table, err := loadTable()
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	sh := &shell{table: table, doctor: "ok", tx: "open", stdout: &out, stderr: &errb, interactive: true,
		vars: map[string]string{}, funcs: map[string]node{}, surfaced: map[string]bool{}}
	// flip to red mid-session: next line re-reads state, git -C push refused
	os.WriteFile(state, []byte(`{"doctor":"red","tx":"closed","doctor_red_kinds":["toy/demo"]}`), 0o644)
	if code := sh.runLine("git -C repo push"); code != 126 {
		t.Fatalf("exit=%d want 126; stderr=%s", code, errb.String())
	}
	s := errb.String()
	for _, want := range []string{"casu state doctor=red tx=closed", "conventions git (git-push)", "git-from-start", "refused: doctor red"} {
		if !strings.Contains(s, want) {
			t.Errorf("stderr missing %q:\n%s", want, s)
		}
	}
	for _, want := range []string{`"decision":"deny"`, `"binding":"global.doctor-ok"`, `"doc":"kb/conventions-process.md"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout envelope missing %q:\n%s", want, out.String())
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(string(log), `"verdict":"refused"`) || !strings.Contains(string(log), `"class":"git-push"`) {
		t.Errorf("record missing verdict/class: %s", log)
	}
	// back to ok/open: write valid, verdict recorded
	os.WriteFile(state, []byte(`{"doctor":"ok","tx":"open"}`), 0o644)
	if code := sh.runLine("echo hi > " + filepath.Join(dir, "x.txt")); code != 0 {
		t.Fatalf("write exit=%d stderr=%s", code, errb.String())
	}
	log, _ = os.ReadFile(filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(string(log), `"verdict":"valid"`) {
		t.Errorf("record missing valid verdict: %s", log)
	}
}
