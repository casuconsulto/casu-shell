package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClassifyAbsoluteAndRsync(t *testing.T) {
	cases := map[string][]string{
		"git-push": {"/usr/bin/git", "push"},
		"ssh":      {"/usr/bin/rsync", "-a", "x", "y"},
		"rm":       {"/bin/rm", "-rf", "x"},
		"read":     {"git", "status"},
	}
	for want, args := range cases {
		if got := classify(&command{args: args}); got != want {
			t.Errorf("%v: got %s want %s", args, got, want)
		}
	}
}

func TestShimRefusesRedGitPush(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	os.WriteFile(state, []byte(`{"doctor":"red","tx":"open","doctor_red_kinds":["x"]}`), 0o600)
	t.Setenv("CASU_SHELL_STATE_FILE", state)
	t.Setenv("CASU_SHELL_CONVENTIONS", "0")
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "history.jsonl"))
	marker := filepath.Join(dir, "orient-marker")
	os.WriteFile(marker, []byte("ok\n"), 0o600)
	t.Setenv("CASU_SHELL_ORIENT_MARKER", marker)
	t.Setenv("CASU_SHELL_ORIENT", "")
	if code := runShim("git", []string{"push"}); code != 126 {
		t.Fatalf("red git push via shim: got %d want 126", code)
	}
}

func TestRealBinarySkipsShimDir(t *testing.T) {
	if got := realBinary("git"); got == "" || filepath.Base(got) != "git" {
		t.Fatalf("real git: %q", got)
	}
}
