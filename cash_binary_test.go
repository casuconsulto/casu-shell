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

// phase 4: real alias/unalias + expand_aliases gating. alias
// defined on an earlier line expands; same-line definition does
// not (bash parse-time rule); expand_aliases off in
// non-interactive means no expansion; trailing-space rule.
func TestCashAliasReal(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "alias-expand", args: []string{"-c", "shopt -s expand_aliases\nalias ll='echo aliased'\nll"}, code: 0, out: "aliased\n", outExact: true},
		{name: "alias-list", args: []string{"-c", "alias ll='echo x'\nalias"}, code: 0, out: "alias ll='echo x'\n", outExact: true},
		{name: "alias-query", args: []string{"-c", "alias ll='echo x'\nalias ll"}, code: 0, out: "alias ll='echo x'\n", outExact: true},
		{name: "alias-query-missing", args: []string{"-c", "alias nope; echo code:$?"}, code: 0, out: "code:1\n", outExact: true, errHas: "not found"},
		{name: "unalias", args: []string{"-c", "shopt -s expand_aliases\nalias ll='echo aliased'\nunalias ll\nll; echo code:$?"}, code: 0, out: "code:127\n", outExact: true},
		{name: "unalias-all", args: []string{"-c", "alias a='echo a'\nalias b='echo b'\nunalias -a\nalias; echo done"}, code: 0, out: "done\n", outExact: true},
		{name: "expand-aliases-off", args: []string{"-c", "alias ll='echo aliased'\nll; echo code:$?"}, code: 0, out: "code:127\n", outExact: true},
		{name: "expand-aliases-toggle-off", args: []string{"-c", "shopt -s expand_aliases\nalias ll='echo aliased'\nshopt -u expand_aliases\nll; echo code:$?"}, code: 0, out: "code:127\n", outExact: true},
		{name: "alias-trailing-space", args: []string{"-c", "shopt -s expand_aliases\nalias e='echo '\nalias hi='hello'\ne hi"}, code: 0, out: "hello\n", outExact: true},
		{name: "alias-chain", args: []string{"-c", "shopt -s expand_aliases\nalias a=b\nalias b='echo chained'\na"}, code: 0, out: "chained\n", outExact: true},
		{name: "alias-self-no-loop", args: []string{"-c", "shopt -s expand_aliases\nalias echo='echo self'\necho hi"}, code: 0, out: "self hi\n", outExact: true},
	})
	// interactive: expand_aliases on by default
	code, out, errb := runCash(t, []string{"-i"}, "alias ll='echo interactive-alias'\nll\nexit\n")
	if code != 0 || !strings.Contains(out, "interactive-alias\n") {
		t.Fatalf("interactive alias code=%d stdout=%q stderr=%q", code, out, errb)
	}
}

// phase 4: ~/.casu-shellrc alias bash=cash routes bash inside
// cash to cash (fake cash on the prepended ~/.local/bin proves
// routing; real-binary semantics verified post-install).
// login -c works because rc sets expand_aliases first.
func TestCashBashAliasRouting(t *testing.T) {
	dir := cashEnv(t)
	os.MkdirAll(filepath.Join(dir, ".local/bin"), 0o755)
	os.WriteFile(filepath.Join(dir, ".local/bin/cash"),
		[]byte("#!/bin/sh\necho \"fake-cash:$*\"\n"), 0o755)
	os.WriteFile(filepath.Join(dir, ".casu-shellrc"),
		[]byte("shopt -s expand_aliases\nalias bash=cash\n"), 0o644)
	// installed cash is found via ~/.local/bin prepended to PATH;
	// point PATH at the fake install dir for the test
	t.Setenv("PATH", filepath.Join(dir, ".local/bin")+":"+os.Getenv("PATH"))
	code, out, errb := runCash(t, []string{"-l", "-c", "bash -euo pipefail -c 'echo inner'"}, "")
	if code != 0 || out != "fake-cash:-euo pipefail -c echo inner\n" {
		t.Fatalf("login bash alias code=%d stdout=%q stderr=%q", code, out, errb)
	}
	code, out, errb = runCash(t, []string{"-i"}, "bash script.sh arg1\nexit\n")
	if code != 0 || !strings.Contains(out, "fake-cash:script.sh arg1\n") {
		t.Fatalf("interactive bash alias code=%d stdout=%q stderr=%q", code, out, errb)
	}
	// command bash bypasses the alias, as in bash
	code, out, _ = runCash(t, []string{"-l", "-c", "command bash -c 'echo real-bash'"}, "")
	if code != 0 || out != "real-bash\n" {
		t.Fatalf("command bash bypass code=%d stdout=%q", code, out)
	}
}

// phase 6: pipeline/structured/redirected stdout never carries
// the orient prompt; it defers to the next plain command in the
// session. doctor smoke shape passes with no receipt.
func TestCashOrientPipelineDeferral(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "data.json"), []byte("[1,2,3]\n"), 0o644)
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	newShell := func() (*shell, *bytes.Buffer) {
		var out, errb bytes.Buffer
		sh := &shell{stdout: &out, stderr: &errb, doctor: "ok", tx: "open",
			orientInject: true}
		sh.ensureInit()
		return sh, &out
	}
	// doctor smoke-pipeline shape, no receipt: exact data out
	sh, out := newShell()
	if code := sh.runLine("echo a; echo b | count"); code != 0 || out.String() != "a\n1\n" {
		t.Fatalf("smoke-pipeline code=%d stdout=%q", code, out.String())
	}
	out.Reset()
	sh.runLine("ls " + dir)
	if !strings.HasPrefix(out.String(), orientPrompt) {
		t.Fatalf("prompt not deferred to next plain: %q", out.String())
	}
	// plain command, structured-object output (cat x.json enriches
	// to json-kind objects, rendered tab-joined): clean + defer
	sh, out = newShell()
	sh.runLine("cat " + filepath.Join(dir, "data.json"))
	if out.String() != "1\n2\n3\n" || sh.orientShown {
		t.Fatalf("structured plain polluted/consumed: %q shown=%v", out.String(), sh.orientShown)
	}
	out.Reset()
	sh.runLine("ls " + dir)
	if !strings.HasPrefix(out.String(), orientPrompt) {
		t.Fatalf("prompt not deferred after json: %q", out.String())
	}
	// stdout redirect: clean + defer, file gets data only
	sh, out = newShell()
	target := filepath.Join(dir, "out.txt")
	sh.runLine("ls " + dir + " > " + target)
	b, _ := os.ReadFile(target)
	if strings.Contains(out.String(), "casu orient") || strings.Contains(string(b), "casu orient") || sh.orientShown {
		t.Fatalf("redirect polluted: stdout=%q file=%q shown=%v", out.String(), b, sh.orientShown)
	}
	out.Reset()
	sh.runLine("ls " + dir)
	if !strings.HasPrefix(out.String(), orientPrompt) {
		t.Fatalf("prompt not deferred after redirect: %q", out.String())
	}
	// pipeline nested in compound: whole invocation defers,
	// no mid-script prompt between commands
	sh, out = newShell()
	sh.runLine("ls " + dir + " | count; ls " + dir)
	if strings.Contains(out.String(), "casu orient") {
		t.Fatalf("mid-script prompt injected: %q", out.String())
	}
	out.Reset()
	sh.runLine("ls " + dir)
	if !strings.HasPrefix(out.String(), orientPrompt) {
		t.Fatalf("prompt not deferred after compound: %q", out.String())
	}
	// quoted pipe is not a pipeline: plain command still eligible
	sh, out = newShell()
	os.WriteFile(filepath.Join(dir, "pipe.txt"), []byte("a|b\n"), 0o644)
	sh.runLine("cat " + filepath.Join(dir, "pipe.txt"))
	if !strings.HasPrefix(out.String(), orientPrompt) {
		t.Fatalf("quoted-pipe plain command not eligible: %q", out.String())
	}
}
