package main

// cash phase 5 tests (docs/cash.md section 3): home rc redirect.
// install/reinstall.sh --rc-only against a temp HOME seeded like
// the real one, a stub cash recording its argv, real bash/zsh/sh
// entry shapes: login/interactive land in cash, -c and scripts
// never hijacked, broken cash falls through with one stderr
// note, CASU_SHELL=1 guard is a no-op, rollback restores the
// pre-redirect rc byte-identical. live-cash verification is
// separate (doctor + fresh login), this pins the guard logic.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func rcTestEnv(home string, extra ...string) []string {
	drop := map[string]bool{
		"HOME": true, "CASU_SHELL": true, "CASU_SHELL_HOME": true,
		"CASU_SHELL_RC": true, "BASH_ENV": true,
		"ZSH_EXECUTION_STRING": true, "ZDOTDIR": true,
	}
	env := []string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			env = append(env, kv)
		}
	}
	env = append(env, "HOME="+home, "CASU_SHELL_HOME="+home)
	return append(env, extra...)
}

func rcRun(t *testing.T, home, stdin string, extra []string, name string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = rcTestEnv(home, extra...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run %s %v: %v", name, args, err)
	}
	return out.String(), errb.String(), code
}

func TestRcRedirect(t *testing.T) {
	home := t.TempDir()
	seedBashrc := "export BASH_ENV=\"$HOME/.config/casu-shell/bash-env.sh\"\n" +
		"case $- in *i*) echo \"casu-shell is the login shell; check casu orient\";; esac\n"
	seedProfile := ". \"$HOME/.cargo/env\"\n" +
		". \"/home/hatch/workspace/.rust/cargo/env\"\n" +
		"export BASH_ENV=\"$HOME/.config/casu-shell/bash-env.sh\"\n"
	seedShellrc := "# casu-shell rc (cash): sourced by login/interactive cash only.\n" +
		"shopt -s expand_aliases\nalias bash=cash\n"
	for name, content := range map[string]string{
		".bashrc": seedBashrc, ".profile": seedProfile, ".casu-shellrc": seedShellrc,
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// stub cash: proves exec + argv without the real binary
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(binDir, "cash")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho \"STUB-CASH args=[$*]\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	install := func(script string, args ...string) (string, string, int) {
		return rcRun(t, home, "", nil, "/bin/sh", append([]string{filepath.Join("install", script)}, args...)...)
	}
	out, errOut, code := install("reinstall.sh", "--rc-only")
	if code != 0 {
		t.Fatalf("reinstall --rc-only code=%d stdout=%s stderr=%s", code, out, errOut)
	}

	rcNames := []string{".bashrc", ".bash_profile", ".profile", ".zshrc", ".zprofile"}
	first := map[string]string{}
	for _, name := range rcNames {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatalf("%s not written: %v", name, err)
		}
		s := string(b)
		first[name] = s
		if !strings.Contains(s, "# >>> casu-shell rc redirect") ||
			!strings.Contains(s, "# <<< casu-shell rc redirect") ||
			!strings.Contains(s, `exec "$HOME/.local/bin/cash"`) ||
			!strings.Contains(s, "casu-shell/bash-env.sh") {
			t.Fatalf("%s missing redirect/BASH_ENV:\n%s", name, s)
		}
	}
	// existing content preserved below the block (fallthrough path)
	if !strings.Contains(first[".bashrc"], "check casu orient") ||
		!strings.Contains(first[".profile"], ".cargo/env") {
		t.Fatalf("pre-redirect content not preserved:\n%s\n%s", first[".bashrc"], first[".profile"])
	}
	// backup: copies of seeded files, absent list for created ones
	backup := filepath.Join(home, ".config", "casu-shell", "rc-backup")
	for name, want := range map[string]string{".bashrc": seedBashrc, ".profile": seedProfile} {
		b, err := os.ReadFile(filepath.Join(backup, name))
		if err != nil || string(b) != want {
			t.Fatalf("backup %s = %q err=%v want seed", name, b, err)
		}
	}
	absent, err := os.ReadFile(filepath.Join(backup, "absent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".bash_profile", ".zshrc", ".zprofile"} {
		if !strings.Contains(string(absent), name+"\n") {
			t.Fatalf("absent list missing %s: %q", name, absent)
		}
	}
	// casu-shellrc: alias untouched, migrated env appended once
	shellrc, _ := os.ReadFile(filepath.Join(home, ".casu-shellrc"))
	if !strings.HasPrefix(string(shellrc), seedShellrc) ||
		strings.Count(string(shellrc), "casu-shell migrated env (cash phase 5)") != 1 ||
		!strings.Contains(string(shellrc), `export BASH_ENV=`) {
		t.Fatalf("casu-shellrc wrong:\n%s", shellrc)
	}

	// idempotent: second run byte-identical everywhere
	if _, errOut, code := install("reinstall.sh", "--rc-only"); code != 0 {
		t.Fatalf("second reinstall code=%d stderr=%s", code, errOut)
	}
	for _, name := range rcNames {
		b, _ := os.ReadFile(filepath.Join(home, name))
		if string(b) != first[name] {
			t.Fatalf("%s changed on second reinstall:\n%s", name, b)
		}
	}
	shellrc2, _ := os.ReadFile(filepath.Join(home, ".casu-shellrc"))
	if string(shellrc2) != string(shellrc) {
		t.Fatalf("casu-shellrc changed on second reinstall:\n%s", shellrc2)
	}

	// entry shapes land in cash with preserved login/interactive
	script := filepath.Join(home, "s.sh")
	os.WriteFile(script, []byte("echo script-ran\n"), 0o644)
	shapes := []struct {
		name, stdin, want string
		args              []string
	}{
		{"/bin/bash", "echo host-ran\nexit\n", "STUB-CASH args=[-l]", []string{"-l"}},
		{"/bin/bash", "echo host-ran\nexit\n", "STUB-CASH args=[-i]", []string{"-i"}},
		{"/bin/bash", "echo host-ran\nexit\n", "STUB-CASH args=[-li]", []string{"-li"}},
		{"/bin/sh", "echo host-ran\nexit\n", "STUB-CASH args=[-l]", []string{"-l"}},
	}
	if _, err := exec.LookPath("/usr/bin/zsh"); err == nil {
		shapes = append(shapes,
			struct {
				name, stdin, want string
				args              []string
			}{"/usr/bin/zsh", "echo host-ran\nexit\n", "STUB-CASH args=[-l]", []string{"-l"}},
			struct {
				name, stdin, want string
				args              []string
			}{"/usr/bin/zsh", "echo host-ran\nexit\n", "STUB-CASH args=[-i]", []string{"-i"}},
			struct {
				name, stdin, want string
				args              []string
			}{"/usr/bin/zsh", "echo host-ran\nexit\n", "STUB-CASH args=[-li]", []string{"-li"}},
		)
	}
	for _, sh := range shapes {
		out, errOut, _ := rcRun(t, home, sh.stdin, nil, sh.name, sh.args...)
		if !strings.Contains(out, sh.want) || strings.Contains(out, "host-ran") {
			t.Fatalf("%s %v stdout=%q stderr=%q want %q, no host-ran", sh.name, sh.args, out, errOut, sh.want)
		}
	}

	// -c commands and scripts are never hijacked
	noHijack := []struct {
		name string
		args []string
	}{
		{"/bin/bash", []string{"-c", "echo cmd-ran"}},
		{"/bin/bash", []string{"-lc", "echo cmd-ran"}},
		{"/bin/bash", []string{"-ic", "echo cmd-ran"}},
		{"/bin/bash", []string{"-l", script}},
		{"/bin/sh", []string{"-lc", "echo cmd-ran"}},
		{"/bin/sh", []string{"-l", script}},
		{"/bin/bash", []string{"-c", ". \"$HOME/.bashrc\"; echo cmd-ran"}},
	}
	if _, err := exec.LookPath("/usr/bin/zsh"); err == nil {
		noHijack = append(noHijack,
			struct {
				name string
				args []string
			}{"/usr/bin/zsh", []string{"-lc", "echo cmd-ran"}},
			struct {
				name string
				args []string
			}{"/usr/bin/zsh", []string{"-ic", "echo cmd-ran"}},
		)
	}
	for _, sh := range noHijack {
		out, errOut, code := rcRun(t, home, "", nil, sh.name, sh.args...)
		want := "cmd-ran"
		if strings.Contains(strings.Join(sh.args, " "), script) {
			want = "script-ran"
		}
		if code != 0 || !strings.Contains(out, want) || strings.Contains(out, "STUB-CASH") {
			t.Fatalf("%s %v code=%d stdout=%q stderr=%q want %q, no stub", sh.name, sh.args, code, out, errOut, want)
		}
	}

	// guard: already in cash (CASU_SHELL=1) = do nothing
	out, errOut, _ = rcRun(t, home, "echo host-ran\nexit\n", []string{"CASU_SHELL=1"}, "/bin/bash", "-li")
	if !strings.Contains(out, "host-ran") || strings.Contains(out+errOut, "STUB-CASH") ||
		strings.Contains(errOut, "missing/not executable") {
		t.Fatalf("guard stdout=%q stderr=%q want host-ran only", out, errOut)
	}

	// doctor rc lines ok against the temp home
	out, _, _ = rcRun(t, home, "", []string{"CASU_SHELL_BIN=" + stub}, "/bin/sh", filepath.Join("install", "doctor.sh"))
	for _, name := range rcNames {
		if !strings.Contains(out, "ok rc-redirect-"+name) {
			t.Fatalf("doctor missing ok rc-redirect-%s:\n%s", name, out)
		}
	}
	if !strings.Contains(out, "ok rc-backup") || !strings.Contains(out, "ok migrated-env") {
		t.Fatalf("doctor missing rc-backup/migrated-env ok:\n%s", out)
	}

	// broken cash: fall through to host shell, one stderr note
	if err := os.Remove(stub); err != nil {
		t.Fatal(err)
	}
	out, errOut, _ = rcRun(t, home, "echo host-ran\nexit\n", nil, "/bin/bash", "-l")
	if !strings.Contains(out, "host-ran") ||
		strings.Count(errOut, "missing/not executable; staying in host shell") != 1 {
		t.Fatalf("broken bash -l stdout=%q stderr=%q want host-ran + one note", out, errOut)
	}
	out, errOut, _ = rcRun(t, home, "echo host-ran\nexit\n", nil, "/bin/bash", "-i")
	if !strings.Contains(out, "host-ran") ||
		strings.Count(errOut, "missing/not executable; staying in host shell") != 1 {
		t.Fatalf("broken bash -i stdout=%q stderr=%q want host-ran + one note", out, errOut)
	}
	if _, err := exec.LookPath("/usr/bin/zsh"); err == nil {
		out, errOut, _ = rcRun(t, home, "echo host-ran\nexit\n", nil, "/usr/bin/zsh", "-li")
		if !strings.Contains(out, "host-ran") ||
			strings.Count(errOut, "missing/not executable; staying in host shell") != 1 {
			t.Fatalf("broken zsh -li stdout=%q stderr=%q want host-ran + one note", out, errOut)
		}
	}

	// rollback: seeded rc restored byte-identical, created rc gone
	if out, errOut, code := install("rollback.sh", "--rc-only"); code != 0 {
		t.Fatalf("rollback --rc-only code=%d stdout=%s stderr=%s", code, out, errOut)
	}
	for name, want := range map[string]string{".bashrc": seedBashrc, ".profile": seedProfile} {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(b) != want {
			t.Fatalf("after rollback %s = %q err=%v want seed", name, b, err)
		}
	}
	for _, name := range []string{".bash_profile", ".zshrc", ".zprofile"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("after rollback %s still exists (err=%v)", name, err)
		}
	}
	// reinstall after rollback re-applies cleanly
	if _, errOut, code := install("reinstall.sh", "--rc-only"); code != 0 {
		t.Fatalf("reinstall after rollback code=%d stderr=%s", code, errOut)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".bashrc"))
	if string(b) != first[".bashrc"] {
		t.Fatalf("re-applied .bashrc differs:\n%s", b)
	}
}
