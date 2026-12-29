package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func slice2Shell(t *testing.T, doctor, tx string) (*shell, *bytes.Buffer) {
	t.Helper()
	table, err := loadTable()
	if err != nil {
		t.Skip("transition table unavailable")
	}
	marker := filepath.Join(t.TempDir(), "orient-marker")
	os.WriteFile(marker, []byte("ok\n"), 0o600)
	t.Setenv("CASU_SHELL_ORIENT_MARKER", marker)
	t.Setenv("CASU_SHELL_ORIENT", "")
	var buf bytes.Buffer
	return &shell{table: table, doctor: doctor, tx: tx, stdout: &buf, stderr: &buf,
		vars: map[string]string{}, funcs: map[string]node{}, surfaced: map[string]bool{}}, &buf
}

func TestPosixCompleteness(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x"), 0o644)
	os.Chdir(dir)
	sh, buf := slice2Shell(t, "ok", "open")
	code := sh.runLine(`for f in *.txt; do echo $f; done; x=$(echo hi); if [ "$x" = hi ]; then echo yes; else echo no; fi; greet() { echo "hello $1"; }; greet oz; i=0; while [ $i -lt 2 ]; do i=$((i+1)); echo $i; done; (cd /; pwd); echo back`)
	if code != 0 {
		t.Fatalf("exit %d out %s", code, buf)
	}
	for _, want := range []string{"a.txt", "b.txt", "yes", "hello oz", "1", "2", "back"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in %q", want, buf)
		}
	}
	if strings.Count(buf.String(), "hello oz") != 1 {
		t.Errorf("function output duplicated: %q", buf)
	}
}

func TestRedDoctorRefusalRealStateShape(t *testing.T) {
	sh, buf := slice2Shell(t, "red", "open")
	if code := sh.runLine("git push"); code != 126 {
		t.Fatalf("want refusal 126 got %d %s", code, buf)
	}
	if !strings.Contains(buf.String(), "refused") {
		t.Errorf("no refusal surface: %q", buf)
	}
}

func TestJSExtensionProtocol(t *testing.T) {
	if _, err := os.Stat("extensions/host.js"); err != nil {
		t.Skip("extensions missing")
	}
	os.Setenv("CASU_SHELL_EXTENSIONS", "extensions")
	defer os.Unsetenv("CASU_SHELL_EXTENSIONS")
	sh, buf := slice2Shell(t, "ok", "open")
	if code := sh.runLine("ps aux | fields pid | count"); code != 0 {
		t.Fatalf("exit %d %s", code, buf)
	}
	if !strings.Contains(buf.String(), "count") && buf.Len() == 0 {
		t.Errorf("empty extension pipeline output")
	}
}
