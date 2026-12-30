package main

// cash phases 3/4/6 tests (docs/cash.md sections 1, 4, 6):
// binary name + argv0 dispatch + interactive banner, bash alias
// via ~/.casu-shellrc, orient pipeline deferral.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// phase 3: cash/casu-shell are shell mode, -cash/-casu-shell are
// login mode (login sources ~/.casu-shellrc), --version/--help
// say cash under either name.
func TestCashArgv0Dispatch(t *testing.T) {
	dir := cashEnv(t)
	os.WriteFile(filepath.Join(dir, ".casu-shellrc"),
		[]byte("MARK=rcmark\n"), 0o644)
	for _, tc := range []struct {
		argv0 string
		want  string
	}{
		{"cash", "login:none\n"},
		{"/home/hatch/.local/bin/cash", "login:none\n"},
		{"casu-shell", "login:none\n"},
		{"-cash", "login:rcmark\n"},
		{"-casu-shell", "login:rcmark\n"},
	} {
		var out, errb bytes.Buffer
		code := runShellMain([]string{tc.argv0, "-c", "echo login:${MARK:-none}"},
			strings.NewReader(""), &out, &errb)
		if code != 0 || out.String() != tc.want {
			t.Fatalf("argv0 %q code=%d stdout=%q stderr=%q want %q",
				tc.argv0, code, out.String(), errb.String(), tc.want)
		}
	}
	for _, argv0 := range []string{"cash", "casu-shell", "-cash"} {
		var out, errb bytes.Buffer
		if code := runShellMain([]string{argv0, "--version"},
			strings.NewReader(""), &out, &errb); code != 0 ||
			!strings.HasPrefix(out.String(), "cash") {
			t.Fatalf("%s --version code=%d stdout=%q", argv0, code, out.String())
		}
		out.Reset()
		if code := runShellMain([]string{argv0, "--help"},
			strings.NewReader(""), &out, &errb); code != 0 ||
			!strings.Contains(out.String(), "usage: cash") {
			t.Fatalf("%s --help code=%d stdout=%.80q", argv0, code, out.String())
		}
	}
}

// phase 3: fresh interactive/login session banner says check
// casu orient on stderr, stdout clean, no duplicate prompt
// before the first command, no receipt written on show.
func TestCashInteractiveBanner(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	t.Setenv("CASU_SHELL_LAUNCH_STDOUT", "")
	var out, prompt bytes.Buffer
	sh := &shell{stdout: &out, stderr: &prompt, doctor: "ok", tx: "open", login: true}
	sh.ensureInit()
	if code := sh.runInteractive(strings.NewReader("ls "+dir+"\nexit\n"), &prompt); code != 0 {
		t.Fatalf("interactive exit %d", code)
	}
	if !strings.Contains(prompt.String(), "check casu orient") {
		t.Fatalf("banner missing check casu orient: %q", prompt.String())
	}
	if strings.Count(prompt.String(), "casu orient") != 1 {
		t.Fatalf("orient prompt duplicated after banner: %q", prompt.String())
	}
	if strings.Contains(out.String(), "casu orient") {
		t.Fatalf("banner leaked to stdout: %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); err == nil {
		t.Fatal("receipt written on banner show, want only on orient run")
	}
	// oriented session: no banner
	sh.markOrientRun()
	out.Reset()
	prompt.Reset()
	sh2 := &shell{stdout: &out, stderr: &prompt, doctor: "ok", tx: "open", login: true}
	sh2.ensureInit()
	sh2.runInteractive(strings.NewReader("exit\n"), &prompt)
	if strings.Contains(prompt.String(), "casu orient") {
		t.Fatalf("banner after orient run: %q", prompt.String())
	}
}
