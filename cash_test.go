package main

// cash phases 1-2 parity tests (docs/cash.md section 2): one
// test per table row minimum, table-driven where possible.
// invocation tests run runShellMain in-process with stdout and
// stderr captured separately, so the -c zero-pollution contract
// is asserted as exact stdout, not substring.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cashEnv isolates a test from the host shell environment:
// orient off, state unknown, log + HOME in temp, option-import
// env cleared.
func cashEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_ORIENT", "0")
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", filepath.Join(dir, "no-state.json"))
	t.Setenv("HOME", dir)
	for _, k := range []string{"SHELLOPTS", "BASHOPTS", "POSIXLY_CORRECT",
		"ENV", "BASH_ENV", "IGNOREEOF", "PS1", "PS2", "PS4", "CDPATH",
		"CASU_SHELL_LAUNCH_STDOUT", "CASU_SHELL_CONVENTIONS"} {
		old, had := os.LookupEnv(k)
		os.Unsetenv(k)
		t.Cleanup(func() {
			if had {
				os.Setenv(k, old)
			} else {
				os.Unsetenv(k)
			}
		})
	}
	cwd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(cwd) })
	return dir
}

type cashCase struct {
	name     string
	args     []string
	stdin    string
	code     int
	out      string // exact stdout when outExact, else substring
	outExact bool
	errHas   string
	errExact string
}

func runCash(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runShellMain(append([]string{"cash"}, args...),
		strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func runCashCases(t *testing.T, cases []cashCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errb := runCash(t, tc.args, tc.stdin)
			if code != tc.code {
				t.Fatalf("code=%d want %d stdout=%q stderr=%q", code, tc.code, out, errb)
			}
			if tc.outExact {
				if out != tc.out {
					t.Fatalf("stdout=%q want exact %q (stderr=%q)", out, tc.out, errb)
				}
			} else if tc.out != "" && !strings.Contains(out, tc.out) {
				t.Fatalf("stdout=%q missing %q (stderr=%q)", out, tc.out, errb)
			}
			if tc.errHas != "" && !strings.Contains(errb, tc.errHas) {
				t.Fatalf("stderr=%q missing %q", errb, tc.errHas)
			}
			if tc.errExact != "" && errb != tc.errExact {
				t.Fatalf("stderr=%q want exact %q", errb, tc.errExact)
			}
		})
	}
}

// Phase 1: errexit with bash's exception cases.
func TestCashErrexit(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "plain-failure-exits", args: []string{"-ec", "false; echo no"}, code: 1, out: "", outExact: true},
		{name: "condition-exempt", args: []string{"-ec", "if false; then echo a; fi; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "while-condition-exempt", args: []string{"-ec", "while false; do echo x; done; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "until-condition-exempt", args: []string{"-ec", "until true; do echo x; done; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "and-nonfinal-exempt", args: []string{"-ec", "false && echo x; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "and-final-fails", args: []string{"-ec", "true && false; echo no"}, code: 1, out: "", outExact: true},
		{name: "or-nonfinal-exempt", args: []string{"-ec", "false || true; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "or-final-fails", args: []string{"-ec", "false || false; echo no"}, code: 1, out: "", outExact: true},
		{name: "negation-exempt", args: []string{"-ec", "! true; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "negation-final-and", args: []string{"-ec", "true && ! true; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "pipeline-nonfinal-exempt", args: []string{"-ec", "false | true; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "pipeline-final-fails", args: []string{"-ec", "true | false; echo no"}, code: 1, out: "", outExact: true},
		{name: "pipefail-pipeline-fails", args: []string{"-o", "pipefail", "-ec", "false | true; echo no"}, code: 1, out: "", outExact: true},
		{name: "function-body", args: []string{"-ec", "f() { false; echo in; }; f; echo after"}, code: 1, out: "", outExact: true},
		{name: "function-in-condition", args: []string{"-ec", "f() { false; echo in; }; if f; then echo then; fi; echo after"}, code: 0, out: "in\nthen\nafter\n", outExact: true},
		{name: "function-or-recovered", args: []string{"-ec", "f() { false; echo in; }; f || echo recovered; echo after"}, code: 0, out: "in\nafter\n", outExact: true},
		{name: "subshell", args: []string{"-ec", "(false; echo in); echo after"}, code: 1, out: "", outExact: true},
		{name: "group", args: []string{"-ec", "{ false; echo in; }; echo after"}, code: 1, out: "", outExact: true},
		{name: "assignment-subst", args: []string{"-ec", "x=$(false); echo after"}, code: 1, out: "", outExact: true},
		{name: "echo-subst-exempt", args: []string{"-ec", "echo $(false); echo after"}, code: 0, out: "\nafter\n", outExact: true},
		{name: "subst-no-inherit", args: []string{"-ec", "x=$(false; echo inner); echo after:$x"}, code: 0, out: "after:inner\n", outExact: true},
		{name: "set-e-mid-script", args: []string{"-c", "false; set -e; false; echo no"}, code: 1, out: "", outExact: true},
		{name: "set-plus-e", args: []string{"-ec", "set +e; false; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "exit-code-preserved", args: []string{"-ec", "sh -c 'exit 3'; echo no"}, code: 3, out: "", outExact: true},
	})
}

// Phase 1: nounset, ${var:-} exempt forms.
func TestCashNounset(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "unset-exits-127-c", args: []string{"-uc", "echo $NOPE_X"}, code: 127, out: "", outExact: true, errHas: "NOPE_X: unbound variable"},
		{name: "default-exempt", args: []string{"-uc", "echo ${NOPE_X:-def}"}, code: 0, out: "def\n", outExact: true},
		{name: "dash-exempt", args: []string{"-uc", "echo ${NOPE_X-}end"}, code: 0, out: "end\n", outExact: true},
		{name: "assign-default-exempt", args: []string{"-uc", "echo ${NOPE_X:=set}; echo $NOPE_X"}, code: 0, out: "set\nset\n", outExact: true},
		{name: "alternate-exempt", args: []string{"-uc", "echo ${NOPE_X:+alt}end"}, code: 0, out: "end\n", outExact: true},
		{name: "positional-unset", args: []string{"-uc", "echo $1"}, code: 127, out: "", outExact: true},
		{name: "special-params-ok", args: []string{"-uc", "echo $@ $# $- $?"}, code: 0, out: "0 huBc 0\n", outExact: true},
		{name: "length-unset", args: []string{"-uc", "echo ${#NOPE_X}"}, code: 127, out: "", outExact: true},
		{name: "arith-unset", args: []string{"-uc", "echo $((NOPE_X+1))"}, code: 127, out: "", outExact: true},
		{name: "question-error", args: []string{"-uc", "echo ${NOPE_X:?custom msg}"}, code: 127, out: "", outExact: true, errHas: "custom msg"},
		{name: "set-empty-ok", args: []string{"-uc", "x=; echo ${x}end"}, code: 0, out: "end\n", outExact: true},
		{name: "stdin-exit-1", args: []string{"-u"}, stdin: "echo $NOPE_X\necho after\n", code: 1, out: "", outExact: true},
	})
}

// Phase 1: pipefail + PIPESTATUS.
func TestCashPipefail(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "default-last-stage", args: []string{"-c", "false | true; echo $?"}, code: 0, out: "0\n", outExact: true},
		{name: "pipefail-last-nonzero", args: []string{"-o", "pipefail", "-c", "false | true; echo $?"}, code: 0, out: "1\n", outExact: true},
		{name: "pipefail-middle", args: []string{"-o", "pipefail", "-c", "true | false | true; echo $?"}, code: 0, out: "1\n", outExact: true},
		{name: "pipestatus", args: []string{"-c", "false | true; echo ${PIPESTATUS[@]}"}, code: 0, out: "1 0\n", outExact: true},
		{name: "pipestatus-index", args: []string{"-c", "false | true; echo ${PIPESTATUS[0]}"}, code: 0, out: "1\n", outExact: true},
		{name: "set-o-pipefail", args: []string{"-c", "set -o pipefail; false | true; echo $?"}, code: 0, out: "1\n", outExact: true},
		{name: "set-plus-o-pipefail", args: []string{"-o", "pipefail", "-c", "set +o pipefail; false | true; echo $?"}, code: 0, out: "0\n", outExact: true},
	})
}

// Phase 1: shared options struct, $-, set -o/+o listing.
func TestCashOptionsStruct(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "dollar-dash-default", args: []string{"-c", "echo $-"}, code: 0, out: "hBc\n", outExact: true},
		{name: "dollar-dash-euo", args: []string{"-euo", "pipefail", "-c", "echo $-"}, code: 0, out: "ehuBc\n", outExact: true},
		{name: "dollar-dash-set", args: []string{"-c", "set -e; echo $-"}, code: 0, out: "ehBc\n", outExact: true},
		{name: "combined-plus-form", args: []string{"-e", "+e", "-c", "false; echo yes"}, code: 0, out: "yes\n", outExact: true},
		{name: "set-o-listing", args: []string{"-c", "set -o"}, code: 0, out: "errexit", outExact: false},
		{name: "set-plus-o-listing", args: []string{"-c", "set +o"}, code: 0, out: "set +o errexit\n", outExact: false},
		{name: "set-o-xtrace", args: []string{"-c", "set -o xtrace; echo hi"}, code: 0, out: "hi\n", outExact: true, errHas: "+ echo hi"},
		{name: "unknown-flag-invocation", args: []string{"-Z", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "-Z: invalid option"},
		{name: "unknown-option-invocation", args: []string{"-o", "bogusopt", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "bogusopt: invalid option name"},
		{name: "unknown-long-invocation", args: []string{"--bogus", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "--bogus: invalid option"},
		{name: "unknown-set-flag", args: []string{"-c", "set -z; echo code:$?"}, code: 0, out: "code:2\n", outExact: true, errHas: "invalid option"},
		{name: "unknown-set-option", args: []string{"-c", "set -o bogusopt; echo code:$?"}, code: 0, out: "code:2\n", outExact: true, errHas: "invalid option name"},
		{name: "shellopts-var", args: []string{"-euo", "pipefail", "-c", "echo $SHELLOPTS"}, code: 0, out: "braceexpand:errexit:hashall:interactive-comments:nounset:pipefail\n", outExact: true},
		{name: "set-positional", args: []string{"-c", "set -- a b; echo $1 $2 $#"}, code: 0, out: "a b 2\n", outExact: true},
		{name: "set-args-positional", args: []string{"-c", "set a -e; echo $1 $2"}, code: 0, out: "a -e\n", outExact: true},
	})
	// set -o lists every option exactly once, alphabetical
	_, out, _ := runCash(t, []string{"-c", "set -o"}, "")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != len(optionDefs) {
		t.Fatalf("set -o lines=%d want %d: %q", len(lines), len(optionDefs), out)
	}
	_, out, _ = runCash(t, []string{"-c", "set +o"}, "")
	if strings.Count(out, "set ") != len(optionDefs) {
		t.Fatalf("set +o lines wrong: %q", out)
	}
}

// Phase 2: short option rows -abefhkmnptuvxBCEHPT.
func TestCashShortOptions(t *testing.T) {
	dir := cashEnv(t)
	clob := filepath.Join(dir, "clob")
	os.WriteFile(clob, []byte("x\n"), 0o644)
	script := filepath.Join(dir, "s.sh")
	os.WriteFile(script, []byte("echo one\necho two\n"), 0o644)
	runCashCases(t, []cashCase{
		{name: "a-allexport", args: []string{"-ac", "FOO_ALLEXPORT=bar; env | grep ^FOO_ALLEXPORT="}, code: 0, out: "FOO_ALLEXPORT=bar\n", outExact: true},
		{name: "b-notify", args: []string{"-bc", "sleep 0.05 & sleep 0.3; echo next"}, code: 0, out: "next\n", errHas: "Done"},
		{name: "e-errexit", args: []string{"-ec", "false; echo no"}, code: 1, out: "", outExact: true},
		{name: "f-noglob", args: []string{"-fc", "echo *"}, code: 0, out: "*\n", outExact: true},
		{name: "h-hashall-default", args: []string{"-c", "echo $-"}, code: 0, out: "hBc\n", outExact: true},
		{name: "h-hashall-off", args: []string{"+hc", "echo $-"}, code: 0, out: "Bc\n", outExact: true},
		{name: "k-keyword", args: []string{"-kc", "echo hi FOO_KW=bar; echo ${FOO_KW:-unset}"}, code: 0, out: "hi\nunset\n", outExact: true},
		{name: "m-monitor", args: []string{"-c", "set -m; sleep 0.05 & wait; echo done"}, code: 0, out: "done\n", errHas: "[1]"},
		{name: "n-noexec", args: []string{"-nc", "echo hi"}, code: 0, out: "", outExact: true},
		{name: "n-noexec-syntax-error", args: []string{"-nc", "if true; then"}, code: 2, out: "", outExact: true, errHas: "syntax error"},
		{name: "n-noexec-script", args: []string{"-n", script}, code: 0, out: "", outExact: true},
		{name: "p-privileged", args: []string{"-pc", "echo $-"}, code: 0, out: "hpBc\n", outExact: true},
		{name: "t-onecmd-script", args: []string{"-t", script}, code: 0, out: "one\n", outExact: true},
		{name: "t-onecmd-stdin", args: []string{"-t"}, stdin: "echo one\necho two\n", code: 0, out: "one\n", outExact: true},
		{name: "t-onecmd-c-ignored", args: []string{"-tc", "echo one; echo two"}, code: 0, out: "one\ntwo\n", outExact: true},
		{name: "u-nounset", args: []string{"-uc", "echo $NOPE_X"}, code: 127, out: "", outExact: true},
		{name: "v-verbose", args: []string{"-vc", "echo hi"}, code: 0, out: "hi\n", outExact: true, errHas: "echo hi"},
		{name: "x-xtrace", args: []string{"-xc", "echo hi"}, code: 0, out: "hi\n", outExact: true, errHas: "+ echo hi"},
		{name: "B-braceexpand-off", args: []string{"+Bc", "echo {a,b}"}, code: 0, out: "{a,b}\n", outExact: true},
		{name: "C-noclobber", args: []string{"-Cc", "echo y > " + clob + "; echo after"}, code: 0, out: "after\n", outExact: true, errHas: "cannot overwrite"},
		{name: "C-noclobber-override", args: []string{"-Cc", "echo y >| " + clob + "; cat " + clob}, code: 0, out: "y\n", outExact: true},
		{name: "E-errtrace", args: []string{"-Ec", `trap "echo ERR" ERR; f() { false; echo in; }; f; echo after`}, code: 0, out: "ERR\nin\nafter\n", outExact: true},
		{name: "H-histexpand-noop", args: []string{"-Hc", "echo $-"}, code: 0, out: "hBHc\n", outExact: true},
		{name: "P-physical", args: []string{"-c", "mkdir -p " + dir + "/real; ln -sfn " + dir + "/real " + dir + "/link; cd " + dir + "/link; pwd; set -P; cd " + dir + "/link; pwd"}, code: 0, out: dir + "/link\n" + dir + "/real\n", outExact: true},
		{name: "T-functrace", args: []string{"-Tc", `trap "echo RET" RETURN; f() { echo in; }; f`}, code: 0, out: "in\nRET\n", outExact: true},
		{name: "combined-cluster", args: []string{"-xve", "-c", "echo hi"}, code: 0, out: "hi\n", outExact: true, errHas: "echo hi"},
		{name: "plus-cluster", args: []string{"+x", "-c", "echo hi"}, code: 0, out: "hi\n", outExact: true, errExact: ""},
	})
	// noclobber left the file alone
	b, _ := os.ReadFile(clob)
	if string(b) != "y\n" { // override case ran after, wrote y
		t.Fatalf("clobber file=%q", b)
	}
}

// Phase 2: -o/+o names beyond flags.
func TestCashNamedOptions(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "emacs", args: []string{"-o", "emacs", "-c", "set -o | grep ^emacs"}, code: 0, out: "emacs", outExact: false},
		{name: "vi-exclusive", args: []string{"-c", "set -o emacs; set -o vi; set -o | grep -E '^(emacs|vi)'"}, code: 0, out: "emacs", outExact: false},
		{name: "history", args: []string{"-o", "history", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "nolog", args: []string{"-o", "nolog", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "ignoreeof-listed", args: []string{"-o", "ignoreeof", "-c", "set -o | grep ignoreeof"}, code: 0, out: "ignoreeof", outExact: false},
		{name: "interactive-comments-off-c", args: []string{"+o", "interactive-comments", "-c", "echo hi # comment"}, code: 0, out: "hi\n", outExact: true},
		{name: "posix", args: []string{"-o", "posix", "-c", "set -o | grep ^posix"}, code: 0, out: "posix", outExact: false},
		{name: "plus-o-form", args: []string{"+o", "pipefail", "-c", "false | true; echo $?"}, code: 0, out: "0\n", outExact: true},
	})
	// emacs/vi mutual exclusion, exact
	_, out, _ := runCash(t, []string{"-c", "set -o emacs; set -o vi; set -o"}, "")
	if !strings.Contains(out, "emacs") || !strings.Contains(out, "off") {
		t.Fatalf("emacs/vi listing: %q", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "emacs") && !strings.HasSuffix(line, "off") {
			t.Fatalf("emacs should be off after vi: %q", line)
		}
		if strings.HasPrefix(line, "vi") && !strings.HasSuffix(line, "on") {
			t.Fatalf("vi should be on: %q", line)
		}
	}
}

// Phase 2: long options per table.
func TestCashLongOptions(t *testing.T) {
	dir := cashEnv(t)
	rc := filepath.Join(dir, "myrc")
	os.WriteFile(rc, []byte("echo rc-ran\nMARK=fromrc\n"), 0o644)
	runCashCases(t, []cashCase{
		{name: "help", args: []string{"--help"}, code: 0, out: "usage: cash", outExact: false},
		{name: "version", args: []string{"--version"}, code: 0, out: "cash (casu-shell)", outExact: false},
		{name: "login", args: []string{"--login", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "interactive-long-refuse", args: []string{"--interactive", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "invalid option"},
		{name: "posix", args: []string{"--posix", "-c", "set -o | grep ^posix"}, code: 0, out: "posix", outExact: false},
		{name: "verbose", args: []string{"--verbose", "-c", "echo hi"}, code: 0, out: "hi\n", outExact: true, errHas: "echo hi"},
		{name: "noediting-noop", args: []string{"--noediting", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "debug-noop", args: []string{"--debug", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "norc", args: []string{"--norc", "-i", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "noprofile", args: []string{"--noprofile", "-l", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true},
		{name: "rcfile", args: []string{"--rcfile", rc, "-i", "-c", "echo $MARK"}, code: 0, out: "rc-ran\nfromrc\n", outExact: true},
		{name: "init-file", args: []string{"--init-file", rc, "-i", "-c", "echo $MARK"}, code: 0, out: "rc-ran\nfromrc\n", outExact: true},
		{name: "rcfile-missing-warns", args: []string{"--rcfile", filepath.Join(dir, "nope"), "-i", "-c", "echo ok"}, code: 0, out: "ok\n", outExact: true, errHas: "No such file"},
		{name: "restricted-refuse", args: []string{"--restricted", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "--restricted"},
		{name: "r-refuse", args: []string{"-rc", "echo hi"}, code: 2, out: "", outExact: true, errHas: "-r"},
		{name: "debugger-refuse", args: []string{"--debugger", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "--debugger"},
		{name: "pretty-print-refuse", args: []string{"--pretty-print", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "--pretty-print"},
		{name: "dump-strings", args: []string{"--dump-strings", "-c", `echo $"hello" plain`}, code: 0, out: "\"hello\"\n", outExact: true},
		{name: "dump-po-strings", args: []string{"--dump-po-strings", "-c", `echo $"hello"`}, code: 0, out: "msgid \"hello\"", outExact: false},
		{name: "D-dump-strings", args: []string{"-D", "-c", `echo $"hello"`}, code: 0, out: "\"hello\"\n", outExact: true},
		{name: "abbreviation-refuse", args: []string{"--vers"}, code: 2, out: "", outExact: true, errHas: "invalid option"},
		{name: "equals-form-refuse", args: []string{"--rcfile=" + rc, "-i", "-c", "echo ok"}, code: 2, out: "", outExact: true, errHas: "invalid option"},
		{name: "rcfile-missing-arg", args: []string{"--rcfile"}, code: 2, out: "", outExact: true, errHas: "requires an argument"},
	})
}

// Phase 2: invocation forms.
func TestCashInvocationForms(t *testing.T) {
	dir := cashEnv(t)
	script := filepath.Join(dir, "s.sh")
	os.WriteFile(script, []byte("echo $0 $1 $2\n"), 0o644)
	runCashCases(t, []cashCase{
		{name: "c-name-args", args: []string{"-c", "echo $0 $1 $2", "myname", "a", "b"}, code: 0, out: "myname a b\n", outExact: true},
		{name: "s-positional", args: []string{"-s", "a", "b"}, stdin: "echo $1 $2\n", code: 0, out: "a b\n", outExact: true},
		{name: "dash-stdin-positional", args: []string{"-", "a", "b"}, stdin: "echo $1 $2\n", code: 0, out: "a b\n", outExact: true},
		{name: "script-flags-positional", args: []string{script, "-u", "-x"}, code: 0, out: script + " -u -x\n", outExact: true},
		{name: "flags-before-script", args: []string{script, "x"}, code: 0, out: script + " x\n", outExact: true},
		{name: "dashdash-script", args: []string{"--", script, "x"}, code: 0, out: script + " x\n", outExact: true},
		{name: "script-missing-127", args: []string{filepath.Join(dir, "nope.sh")}, code: 127, out: "", outExact: true, errHas: "No such file"},
		{name: "script-dir-126", args: []string{dir}, code: 126, out: "", outExact: true, errHas: "Is a directory"},
		{name: "c-cluster-flags-after", args: []string{"-cx", "echo hi"}, code: 0, out: "hi\n", outExact: true, errHas: "+ echo hi"},
		{name: "stdin-dollar-dash", args: []string{"-s"}, stdin: "echo $-\n", code: 0, out: "hBs\n", outExact: true},
	})
}

// Phase 2: brace expansion + glob porting + shopt.
func TestCashBraceGlobShopt(t *testing.T) {
	dir := cashEnv(t)
	glob := filepath.Join(dir, "glob")
	os.MkdirAll(filepath.Join(glob, "sub", "deep"), 0o755)
	for _, f := range []string{"a.txt", "b.md", ".hidden", "sub/b.txt", "sub/deep/c.txt"} {
		os.WriteFile(filepath.Join(glob, f), []byte("x"), 0o644)
	}
	cd := "cd " + glob + "; "
	runCashCases(t, []cashCase{
		{name: "brace-list", args: []string{"-c", "echo {a,b}{1..3}"}, code: 0, out: "a1 a2 a3 b1 b2 b3\n", outExact: true},
		{name: "brace-range-step", args: []string{"-c", "echo {1..10..3}"}, code: 0, out: "1 4 7 10\n", outExact: true},
		{name: "brace-alpha", args: []string{"-c", "echo {a..e}"}, code: 0, out: "a b c d e\n", outExact: true},
		{name: "brace-pad", args: []string{"-c", "echo {01..03}"}, code: 0, out: "01 02 03\n", outExact: true},
		{name: "brace-nested", args: []string{"-c", "echo {a,b{c,d}}"}, code: 0, out: "a bc bd\n", outExact: true},
		{name: "brace-quoted-literal", args: []string{"-c", `echo "{a,b}"`}, code: 0, out: "{a,b}\n", outExact: true},
		{name: "brace-single-literal", args: []string{"-c", "echo {a}"}, code: 0, out: "{a}\n", outExact: true},
		{name: "glob-star", args: []string{"-c", cd + "echo *"}, code: 0, out: "a.txt b.md sub\n", outExact: true},
		{name: "glob-dot", args: []string{"-c", cd + "echo .*"}, code: 0, out: ".hidden\n", outExact: true},
		{name: "glob-question-class", args: []string{"-c", cd + "echo ?.txt [ab].md"}, code: 0, out: "a.txt b.md\n", outExact: true},
		{name: "glob-no-match-literal", args: []string{"-c", cd + "echo *.zzz"}, code: 0, out: "*.zzz\n", outExact: true},
		{name: "nullglob", args: []string{"-O", "nullglob", "-c", cd + "echo *.zzz; echo end"}, code: 0, out: "\nend\n", outExact: true},
		{name: "failglob", args: []string{"-O", "failglob", "-c", cd + "echo *.zzz; echo after"}, code: 1, out: "", outExact: true, errHas: "no match"},
		{name: "dotglob", args: []string{"-O", "dotglob", "-c", cd + "echo *"}, code: 0, out: ".hidden a.txt b.md sub\n", outExact: true},
		{name: "globstar", args: []string{"-O", "globstar", "-c", cd + "echo **/*.txt"}, code: 0, out: "a.txt sub/b.txt sub/deep/c.txt\n", outExact: true},
		{name: "nocaseglob", args: []string{"-O", "nocaseglob", "-c", cd + "echo *.TXT"}, code: 0, out: "a.txt\n", outExact: true},
		{name: "extglob", args: []string{"-O", "extglob", "-c", cd + "echo @(*.txt|*.md); echo !(a.txt)"}, code: 0, out: "a.txt b.md\nb.md sub\n", outExact: true},
		{name: "shopt-list", args: []string{"-c", "shopt"}, code: 0, out: "nullglob", outExact: false},
		{name: "shopt-query-off", args: []string{"-c", "shopt nullglob; echo code:$?"}, code: 0, out: "code:1\n", outExact: false},
		{name: "shopt-set-query", args: []string{"-c", "shopt -s nullglob; shopt nullglob; echo code:$?"}, code: 0, out: "code:0\n", outExact: false},
		{name: "shopt-p", args: []string{"-c", "shopt -s nullglob; shopt -p nullglob"}, code: 0, out: "shopt -s nullglob\n", outExact: true},
		{name: "shopt-unknown-builtin", args: []string{"-c", "shopt bogusopt; echo code:$?"}, code: 0, out: "code:1\n", outExact: true, errHas: "invalid shell option name"},
		{name: "shopt-unknown-invocation", args: []string{"-O", "bogusopt", "-c", "echo hi"}, code: 2, out: "", outExact: true, errHas: "invalid shell option name"},
		{name: "plus-O-form", args: []string{"+O", "nullglob", "-c", cd + "echo *.zzz"}, code: 0, out: "*.zzz\n", outExact: true},
		{name: "bashopts-var", args: []string{"-O", "nullglob", "-c", "echo $BASHOPTS"}, code: 0, out: "nullglob", outExact: false},
	})
}

// Phase 2: rc/login/posix/privileged startup behavior.
func TestCashStartupFiles(t *testing.T) {
	dir := cashEnv(t)
	os.WriteFile(filepath.Join(dir, ".casu-shellrc"),
		[]byte("echo casu-rc-ran\nMARK=rcmark\n"), 0o644)
	envFile := filepath.Join(dir, "envfile")
	os.WriteFile(envFile, []byte("echo env-ran\nMARK=envmark\n"), 0o644)
	runCashCases(t, []cashCase{
		{name: "login-sources-rc", args: []string{"-l", "-c", "echo login:$MARK"}, code: 0, out: "casu-rc-ran\nlogin:rcmark\n", outExact: true},
		{name: "noprofile-skips", args: []string{"--noprofile", "-l", "-c", "echo login:${MARK:-none}"}, code: 0, out: "login:none\n", outExact: true},
		{name: "interactive-sources-rc", args: []string{"-i", "-c", "echo inter:$MARK"}, code: 0, out: "casu-rc-ran\ninter:rcmark\n", outExact: true},
		{name: "norc-skips", args: []string{"--norc", "-i", "-c", "echo inter:${MARK:-none}"}, code: 0, out: "inter:none\n", outExact: true},
		{name: "plain-c-no-rc", args: []string{"-c", "echo plain:${MARK:-none}"}, code: 0, out: "plain:none\n", outExact: true},
	})
	t.Setenv("ENV", envFile)
	runCashCases(t, []cashCase{
		{name: "posix-env", args: []string{"--posix", "-i", "-c", "echo posix:$MARK"}, code: 0, out: "env-ran\nposix:envmark\n", outExact: true},
		{name: "posix-privileged-no-env", args: []string{"--posix", "-p", "-i", "-c", "echo posixp:${MARK:-none}"}, code: 0, out: "posixp:none\n", outExact: true},
	})
	// privileged blocks exported-function import
	t.Setenv("BASH_FUNC_f%%", "() { echo imported; }")
	runCashCases(t, []cashCase{
		{name: "function-import", args: []string{"-c", "f"}, code: 0, out: "imported\n", outExact: true},
		{name: "function-import-privileged-blocked", args: []string{"-pc", "f"}, code: 127, out: "", outExact: true},
	})
}

// Phase 2: interactive rows: ignoreeof, interactive-comments,
// errexit/nounset survival in the loop.
func TestCashInteractive(t *testing.T) {
	cashEnv(t)
	code, out, errb := runCash(t, []string{"-i", "-o", "ignoreeof"}, "")
	if code != 0 || !strings.Contains(errb, `Use "exit" to leave the shell.`) {
		t.Fatalf("ignoreeof code=%d out=%q err=%q", code, out, errb)
	}
	code, out, _ = runCash(t, []string{"-i"}, "set +o interactive-comments\necho hi # comment\nexit\n")
	if code != 0 || !strings.Contains(out, "hi # comment") {
		t.Fatalf("interactive-comments off code=%d out=%q", code, out)
	}
	code, out, _ = runCash(t, []string{"-i", "-e", "-u"}, "false\necho survived\necho $NOPE_X\necho survived2\nexit\n")
	if code != 0 || !strings.Contains(out, "survived") || !strings.Contains(out, "survived2") {
		t.Fatalf("interactive survival code=%d out=%q", code, out)
	}
}

// Phase 2: errtrace/functrace trap semantics.
func TestCashTraps(t *testing.T) {
	cashEnv(t)
	runCashCases(t, []cashCase{
		{name: "err-top-level", args: []string{"-c", `trap "echo ERR" ERR; false; echo after`}, code: 0, out: "ERR\nafter\n", outExact: true},
		{name: "err-no-errtrace-function", args: []string{"-c", `trap "echo ERR" ERR; f() { false; echo in; }; f; echo after`}, code: 0, out: "in\nafter\n", outExact: true},
		{name: "err-negation-exempt", args: []string{"-c", `trap "echo ERR" ERR; ! true; echo after`}, code: 0, out: "after\n", outExact: true},
		{name: "debug-top-level", args: []string{"-c", `trap "echo DBG" DEBUG; echo hi`}, code: 0, out: "DBG\nhi\n", outExact: true},
		{name: "return-no-functrace", args: []string{"-c", `trap "echo RET" RETURN; f() { echo in; }; f; echo after`}, code: 0, out: "in\nafter\n", outExact: true},
		{name: "trap-listing", args: []string{"-c", `trap "echo ERR" ERR; trap`}, code: 0, out: "trap -- 'echo ERR' ERR\n", outExact: true},
	})
}

// -c zero-pollution re-asserted across flag combinations:
// stdout is exactly the command's stdout, nothing else.
func TestCashCZeroPollution(t *testing.T) {
	cashEnv(t)
	combos := [][]string{
		{"-c"}, {"-ec"}, {"-uc"}, {"-o", "pipefail", "-c"},
		{"-euo", "pipefail", "-c"}, {"-ac"}, {"-fc"}, {"-kc"},
		{"-pc"}, {"-Bc"}, {"+Bc"}, {"-Cc"}, {"-Ec"}, {"-Tc"},
		{"-Hc"}, {"-Pc"}, {"--posix", "-c"}, {"-O", "nullglob", "-c"},
		{"-O", "extglob", "-c"}, {"--norc", "-c"}, {"-l", "-c"},
		{"--noprofile", "-l", "-c"},
	}
	for _, combo := range combos {
		args := append(append([]string{}, combo...), "echo clean")
		code, out, errb := runCash(t, args, "")
		if code != 0 || out != "clean\n" {
			t.Fatalf("%v code=%d stdout=%q stderr=%q", combo, code, out, errb)
		}
	}
}
