package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// tx-lifecycle hooks (spec tx-lifecycle): exec.pre may refuse (transition
// validation in runSimple), exec.post records. hooks/conditions silent by
// default; CASU_SHELL_VERBOSE=1 announces firings on stderr. git-push
// exec.post notifies casu lifecycle so a feature tx discharges on push.
func (sh *shell) fireHook(hook, class, cmd string, exit int) {
	start := time.Now()
	defer func() {
		ms := float64(time.Since(start).Microseconds()) / 1000
		if os.Getenv("CASU_SHELL_VERBOSE") == "1" {
			fmt.Fprintf(sh.stderr, "casu-shell: hook %s class=%s exit=%d ms=%.2f\n", hook, class, exit, ms)
		}
		record(map[string]any{"hook": hook, "class": class, "cmd": cmd, "exit": exit,
			"doctor": sh.doctor, "tx": sh.tx, "ms": ms, "budgetMs": 50,
			"overBudget": hook == "exec.pre" && ms > 50})
	}()
	if hook == "exec.post" && class == "git-push" && exit == 0 &&
		os.Getenv("CASU_SHELL_LIFECYCLE") != "0" &&
		os.Getenv("CASU_SHELL_STATE_FILE") == "" {
		cwd, _ := os.Getwd()
		args := append(casuCLI()[1:], "lifecycle", "exec-post",
			"--cwd", cwd, "--command", cmd, "--exit", "0", "--class", class, "--json")
		out, err := exec.Command(casuCLI()[0], args...).Output()
		if err == nil && strings.Contains(string(out), "tx-") &&
			os.Getenv("CASU_SHELL_VERBOSE") == "1" {
			fmt.Fprintf(sh.stderr, "casu-shell: lifecycle exec-post %s\n", strings.TrimSpace(string(out)))
		}
	}
}
