package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// real casu state: `casu shell-state --json` (doctor red = unacknowledged
// error kinds, tx open from snapshots), cached 60s. env-fed state is gone;
// CASU_SHELL_STATE_FILE overrides only for tests.
type casuState struct {
	Doctor string   `json:"doctor"`
	Red    []string `json:"doctor_red_kinds"`
	Tx     string   `json:"tx"`
}

func casuCLI() []string {
	if v := os.Getenv("CASU_SHELL_CASU_CMD"); v != "" {
		return strings.Fields(v)
	}
	home, _ := os.UserHomeDir()
	return []string{"node", filepath.Join(home, "workspace/casu/src/casu.js")}
}

func fetchState() casuState {
	if f := os.Getenv("CASU_SHELL_STATE_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			var st casuState
			if json.Unmarshal(b, &st) == nil {
				return st
			}
		}
		return casuState{Doctor: "unknown", Tx: "none"}
	}
	home, _ := os.UserHomeDir()
	cache := filepath.Join(home, ".cache/casu-shell/state.json")
	if info, err := os.Stat(cache); err == nil && time.Since(info.ModTime()) < 60*time.Second {
		if b, err := os.ReadFile(cache); err == nil {
			var st casuState
			if json.Unmarshal(b, &st) == nil {
				return st
			}
		}
	}
	args := append(casuCLI()[1:], "shell-state", "--json")
	out, err := exec.Command(casuCLI()[0], args...).Output()
	if err != nil {
		return casuState{Doctor: "unknown", Tx: "none"}
	}
	var st casuState
	if json.Unmarshal(out, &st) != nil {
		return casuState{Doctor: "unknown", Tx: "none"}
	}
	os.MkdirAll(filepath.Dir(cache), 0o755)
	os.WriteFile(cache, out, 0o600)
	return st
}

var classConventions = map[string]string{
	"git-push": "git", "ssh": "ssh", "deploy": "deploy", "dns": "deploy",
	"rm": "direction", "write": "code",
}

// conventions surface on state-changing commands, once per class per process.
func (sh *shell) surfaceConventions(class string) {
	typ, ok := classConventions[class]
	if !ok || sh.surfaced[class] {
		return
	}
	sh.surfaced[class] = true
	args := append(casuCLI()[1:], "conventions", typ, "--minimal")
	out, err := exec.Command(casuCLI()[0], args...).Output()
	if err != nil {
		return
	}
	lines := strings.Split(string(out), "\n")
	fmt.Fprintf(sh.stderr, "casu-shell: conventions %s (%s):\n", typ, class)
	for _, l := range lines {
		if strings.HasPrefix(l, "- [gate]") {
			fmt.Fprintln(sh.stderr, " ", l)
		}
	}
}
