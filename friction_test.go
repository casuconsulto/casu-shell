package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrictionBuiltinLogsWithLastCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "DOGFOOD.md")
	t.Setenv("CASU_SHELL_DOGFOOD", path)
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "history.jsonl"))
	sh := &shell{doctor: "ok"}
	sh.ensureInit()
	sh.stdout = &strings.Builder{}
	sh.stderr = &strings.Builder{}
	sh.runLine("echo hello")
	if sh.lastCmd != "echo hello" {
		t.Fatalf("lastCmd = %q", sh.lastCmd)
	}
	sh.runLine("friction echo output lost its trailing space")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "[open] echo output lost its trailing space") {
		t.Fatalf("entry missing:\n%s", text)
	}
	if !strings.Contains(text, "- last: `echo hello` (class read, exit 0,") {
		t.Fatalf("last-command context missing:\n%s", text)
	}
	// friction itself must not become the last command
	sh.runLine("friction second note")
	b, _ = os.ReadFile(path)
	if strings.Count(string(b), "`echo hello`") != 2 {
		t.Fatalf("friction overwrote lastCmd:\n%s", b)
	}
	entries := readFriction()
	if len(entries) != 2 || entries[0].Status != "open" {
		t.Fatalf("entries = %+v", entries)
	}
	out, code := sh.frictionBuiltin([]string{"count"})
	if code != 0 || !strings.Contains(out.text, "2 friction entries, 2 open") {
		t.Fatalf("count = %q code %d", out.text, code)
	}
	out, _ = sh.frictionBuiltin([]string{"review"})
	if len(out.objects) != 2 {
		t.Fatalf("review objects = %v", out.objects)
	}
}

func TestParseFrictionStatuses(t *testing.T) {
	entries := parseFriction("## 2026-12-29T02:30:00-06:00 [open] a\n- last: `ls` (class read, exit 0, cwd /tmp)\n\n## 2026-12-30T02:30:00-06:00 [fixed 2026-12-31] b\n")
	if len(entries) != 2 || entries[1].Status != "fixed" || entries[0].Last == "" {
		t.Fatalf("entries = %+v", entries)
	}
}
