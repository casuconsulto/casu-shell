package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// tx-lifecycle hooks (spec tx-lifecycle): exec.pre may veto (veto.go:
// deny+reason envelope on stdout, exit 126, command never runs),
// exec.post records. hooks/conditions silent by
// default; CASU_SHELL_VERBOSE=1 announces firings on stderr. git-push
// exec.post notifies casu lifecycle so a feature tx discharges on push.
func (sh *shell) fireHook(hook, class, cmd string, exit int) {
	sh.fireHookArgs(hook, class, cmd, exit, strings.Fields(cmd), nil)
}

// fileEventsFor derives file.* event context from a finished command:
// touch/cp/mv/mkdir/ln/tee/rm/redirect targets become event handles
// {kind,file:{path,exists,size,mtime,sha256},actor,at,command,exit}.
func fileEventsFor(args []string, redirect map[string]string, cmd string, exit int) []map[string]any {
	if exit != 0 || len(args) == 0 {
		return nil
	}
	nonFlag := []string{}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			nonFlag = append(nonFlag, a)
		}
	}
	type ev struct{ kind, path string }
	var evs []ev
	switch filepath.Base(args[0]) {
	case "touch", "tee":
		for _, f := range nonFlag {
			evs = append(evs, ev{"file.modified", f})
		}
	case "mkdir":
		for _, f := range nonFlag {
			evs = append(evs, ev{"file.created", f})
		}
	case "rm":
		for _, f := range nonFlag {
			evs = append(evs, ev{"file.deleted", f})
		}
	case "cp", "ln":
		if len(nonFlag) >= 2 {
			evs = append(evs, ev{"file.created", nonFlag[len(nonFlag)-1]})
		}
	case "mv":
		if len(nonFlag) >= 2 {
			evs = append(evs, ev{"file.deleted", nonFlag[0]},
				ev{"file.created", nonFlag[len(nonFlag)-1]})
		}
	}
	for _, op := range []string{">", ">>"} {
		if redirect[op] != "" {
			kind := "file.created"
			if op == ">>" {
				kind = "file.modified"
			}
			evs = append(evs, ev{kind, redirect[op]})
		}
	}
	cwd, _ := os.Getwd()
	out := []map[string]any{}
	for _, e := range evs {
		abs := e.path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(cwd, abs)
		}
		handle := map[string]any{"kind": "file", "path": abs, "exists": false}
		if st, err := os.Stat(abs); err == nil {
			handle["exists"] = true
			handle["size"] = st.Size()
			handle["mtime"] = st.ModTime().UTC().Format(time.RFC3339)
			if st.Size() <= 1<<20 && !st.IsDir() {
				if b, err := os.ReadFile(abs); err == nil {
					sum := sha256.Sum256(b)
					handle["sha256"] = hex.EncodeToString(sum[:])
				}
			}
		}
		out = append(out, map[string]any{"kind": e.kind, "file": handle,
			"actor": "agent", "at": time.Now().UTC().Format(time.RFC3339),
			"command": cmd, "exit": exit})
	}
	return out
}

func (sh *shell) fireHookArgs(hook, class, cmd string, exit int, args []string, redirect map[string]string) {
	var events []map[string]any
	if hook == "exec.post" {
		events = fileEventsFor(args, redirect, cmd, exit)
	}
	start := time.Now()
	defer func() {
		ms := float64(time.Since(start).Microseconds()) / 1000
		if os.Getenv("CASU_SHELL_VERBOSE") == "1" {
			fmt.Fprintf(sh.stderr, "casu-shell: hook %s class=%s exit=%d ms=%.2f\n", hook, class, exit, ms)
		}
		rec := map[string]any{"hook": hook, "class": class, "cmd": cmd, "exit": exit,
			"doctor": sh.doctor, "tx": sh.tx, "ms": ms, "budgetMs": 50,
			"overBudget": hook == "exec.pre" && ms > 50}
		if len(events) > 0 {
			rec["events"] = events
		}
		record(rec)
	}()
	if hook == "exec.post" && exit == 0 && (class == "git-push" || len(events) > 0) &&
		os.Getenv("CASU_SHELL_LIFECYCLE") != "0" &&
		os.Getenv("CASU_SHELL_STATE_FILE") == "" {
		cwd, _ := os.Getwd()
		args := append(casuCLI()[1:], "lifecycle", "exec-post",
			"--cwd", cwd, "--command", cmd, "--exit", "0", "--class", class, "--json")
		if len(events) > 0 {
			if b, err := json.Marshal(events); err == nil {
				args = append(args, "--events", string(b))
			}
		}
		out, err := exec.Command(casuCLI()[0], args...).Output()
		if err == nil && strings.Contains(string(out), "tx-") &&
			os.Getenv("CASU_SHELL_VERBOSE") == "1" {
			fmt.Fprintf(sh.stderr, "casu-shell: lifecycle exec-post %s\n", strings.TrimSpace(string(out)))
		}
	}
}

// sessionEndHook (spec casu-progress owner-binding, oz
// 2027-01-02): cash session exit fires session-end for tx
// bound to that session — evidence reconcile in casu, never
// silence. only when this process owns the session id and a
// tx command ran here; inherited sessions outlive the
// process. opt out CASU_SHELL_SESSION_END=0 or lifecycle=0.
func (sh *shell) sessionEndHook(code int) {
	if !sh.sessionOwned || !sh.txTouched ||
		os.Getenv("CASU_SHELL_SESSION_END") == "0" ||
		os.Getenv("CASU_SHELL_LIFECYCLE") == "0" ||
		os.Getenv("CASU_SHELL_STATE_FILE") != "" {
		return
	}
	args := append(casuCLI()[1:], "lifecycle", "session-end",
		"--session", sh.sessionID(), "--json")
	if code != 0 {
		args = append(args, "--orphan")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, casuCLI()[0], args...).Output()
	if os.Getenv("CASU_SHELL_VERBOSE") == "1" {
		if err != nil {
			fmt.Fprintf(sh.stderr, "casu-shell: session-end %v\n", err)
		} else {
			fmt.Fprintf(sh.stderr, "casu-shell: session-end %s\n",
				strings.TrimSpace(string(out)))
		}
	}
}
