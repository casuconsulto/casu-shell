package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func launchTestEnv(t *testing.T, flag string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CASU_SHELL_LAUNCH_STDOUT", flag)
	t.Setenv("CASU_SHELL_ORIENT", "")
	t.Setenv("CASU_SHELL_ORIENT_MARKER", filepath.Join(dir, "marker"))
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	t.Setenv("CASU_SHELL_STATE_FILE", "")
	return dir
}

// flag off (default): no banner, orient injection untouched.
func TestLaunchBannerOffByDefault(t *testing.T) {
	dir := launchTestEnv(t, "")
	os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("x"), 0o644)
	var out, errb bytes.Buffer
	sh := &shell{stdout: &out, stderr: &errb, doctor: "ok", tx: "open",
		orientInject: true}
	sh.ensureInit()
	if sh.maybeLaunchBanner() {
		t.Fatal("banner printed with flag off")
	}
	if out.Len() != 0 {
		t.Fatalf("stdout polluted with flag off: %q", out.String())
	}
	// orient injection still fires on first non-trivial command
	if code := sh.runLine("ls " + dir); code != 0 {
		t.Fatalf("ls exit %d stderr %q", code, errb.String())
	}
	if !strings.HasPrefix(out.String(), orientPrompt) {
		t.Fatalf("orient injection broken: %q", out.String())
	}
	if strings.Contains(out.String(), "launch banner") {
		t.Fatalf("banner leaked with flag off: %q", out.String())
	}
}

// flag on, -c path: banner on stdout before the command (empty
// command included), stderr clean, once per session, no duplicate
// orient injection, marker never written.
func TestLaunchBannerStdout(t *testing.T) {
	dir := launchTestEnv(t, "1")
	os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("x"), 0o644)
	var out, errb bytes.Buffer
	sh := &shell{stdout: &out, stderr: &errb, doctor: "ok", tx: "open",
		orientInject: true}
	sh.ensureInit()
	if !sh.maybeLaunchBanner() {
		t.Fatal("banner not printed with flag on")
	}
	if out.String() != launchBanner {
		t.Fatalf("banner stdout wrong: %q", out.String())
	}
	if errb.Len() != 0 {
		t.Fatalf("banner leaked to stderr: %q", errb.String())
	}
	// once per session
	if sh.maybeLaunchBanner() {
		t.Fatal("banner repeated in same session")
	}
	// empty -c command: stdout is the banner alone
	if code := sh.runLine(""); code != 0 {
		t.Fatalf("empty line exit %d", code)
	}
	if out.String() != launchBanner {
		t.Fatalf("empty command stdout wrong: %q", out.String())
	}
	// first real command: no duplicate orient injection
	out.Reset()
	if code := sh.runLine("ls " + dir); code != 0 {
		t.Fatalf("ls exit %d stderr %q", code, errb.String())
	}
	if strings.Contains(out.String(), "casu orient") ||
		!strings.Contains(out.String(), "alpha.txt") {
		t.Fatalf("duplicate orient after banner: %q", out.String())
	}
	// showing the banner writes no orient marker
	if _, err := os.Stat(filepath.Join(dir, "marker")); err == nil {
		t.Fatal("marker written on banner, want only on orient run")
	}
	// recorded
	log, _ := os.ReadFile(filepath.Join(dir, "log.jsonl"))
	if !strings.Contains(string(log), `"mode":"launch-stdout"`) {
		t.Fatalf("banner not recorded: %s", log)
	}
	// new session: banner prints again (launch channel test)
	out.Reset()
	sh2 := &shell{stdout: &out, stderr: &errb, doctor: "ok", tx: "open"}
	sh2.ensureInit()
	if !sh2.maybeLaunchBanner() || out.String() != launchBanner {
		t.Fatalf("new session banner missing: %q", out.String())
	}
}

// flag on, interactive: banner on stdout before first prompt,
// prompt stays on stderr, no orient stderr duplicate.
func TestLaunchBannerInteractive(t *testing.T) {
	launchTestEnv(t, "1")
	var out, prompt bytes.Buffer
	sh := &shell{stdout: &out, stderr: &prompt, doctor: "ok", tx: "open"}
	sh.ensureInit()
	if code := sh.runInteractive(strings.NewReader("ls /tmp\n"), &prompt); code != 0 {
		t.Fatalf("interactive exit %d", code)
	}
	if !strings.HasPrefix(out.String(), launchBanner) {
		t.Fatalf("interactive stdout missing banner prefix: %q", out.String())
	}
	if strings.Contains(prompt.String(), "casu orient") {
		t.Fatalf("orient prompt duplicated on stderr: %q", prompt.String())
	}
}

// flag values: "0"/"false" disable.
func TestLaunchStdoutFlagValues(t *testing.T) {
	for _, v := range []string{"", "0", "false", "FALSE"} {
		t.Setenv("CASU_SHELL_LAUNCH_STDOUT", v)
		if launchStdoutEnabled() {
			t.Fatalf("flag %q should disable", v)
		}
	}
	for _, v := range []string{"1", "true", "yes"} {
		t.Setenv("CASU_SHELL_LAUNCH_STDOUT", v)
		if !launchStdoutEnabled() {
			t.Fatalf("flag %q should enable", v)
		}
	}
}
