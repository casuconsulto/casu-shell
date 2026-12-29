package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// orient injection = lifecycle binding global.orient-inject:
// exec.pre + condition orient.not-received + action inject-stdout
// (spec tx-lifecycle canonical example). this file is the
// inject-stdout action adapter + orient.not-received predicate;
// conventions surfacing is global.conventions-surface, same shape.
// orient prompt (oz 2026-12-29): any new casu-shell instance, before
// the first command, prompts to run casu orient first. the prompt
// repeats in every new instance until casu orient actually runs that
// day: the marker is written on run, never on show, and trivial
// commands (--help, echo, pwd, ...) neither trigger nor consume it.
// interactive: stderr before the command. non-interactive (-c,
// script, piped stdin): agent exec harnesses surface stdout as the
// command result and stderr is easily missed, so the first
// non-trivial command's stdout is buffered and the prompt prepended
// to it; json output gets an envelope field instead of corruption.
// dismissible via CASU_SHELL_ORIENT=0, recorded.
const orientPrompt = "casu-shell: to orient yourself to what you need to do, run: casu orient\n" +
	"casu-shell: repeats each new shell until casu orient runs today; CASU_SHELL_ORIENT=0 dismisses\n"

func orientMarker(now time.Time) string {
	if v := os.Getenv("CASU_SHELL_ORIENT_MARKER"); v != "" {
		return v
	}
	return filepath.Join(effectiveHome(), ".cache/casu-shell",
		"orient-"+now.Format("2006-01-02"))
}

func orientDone() bool {
	_, err := os.Stat(orientMarker(time.Now()))
	return err == nil
}

// isTrivialLine: commands that neither trigger nor consume the
// orient prompt. compound lines are never trivial.
func isTrivialLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return true
	}
	if strings.ContainsAny(line, ";|&<>`$()") {
		return false
	}
	fields := strings.Fields(line)
	for len(fields) > 0 {
		if k, _, ok := strings.Cut(fields[0], "="); ok && validName(k) {
			fields = fields[1:]
			continue
		}
		break
	}
	if len(fields) == 0 {
		return true
	}
	switch filepath.Base(fields[0]) {
	case "echo", "printf", "pwd", "true", "false", ":", "help",
		"--help", "-h", "--version", "-V", "version":
		return true
	}
	// casu --help / casu orient itself: no prompt, no consumption
	if isCasuCmd(fields) {
		if len(fields) == 1 {
			return true
		}
		switch fields[1] {
		case "--help", "-h", "help", "orient":
			return true
		}
	}
	return false
}

func isCasuCmd(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if filepath.Base(args[0]) == "casu" {
		return true
	}
	// node .../casu/src/casu.js orient
	return len(args) > 1 && filepath.Base(args[1]) == "casu.js"
}

func isOrientRun(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if filepath.Base(args[0]) == "casu" {
		return len(args) > 1 && args[1] == "orient"
	}
	return len(args) > 2 && filepath.Base(args[1]) == "casu.js" && args[2] == "orient"
}

// markOrientRun writes the day marker; called only when casu orient
// actually ran successfully.
func markOrientRun() {
	marker := orientMarker(time.Now())
	os.MkdirAll(filepath.Dir(marker), 0o755)
	os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
}

// orientDue: prompt owed before line. showing never writes the
// marker; only a successful casu orient run does.
func (sh *shell) orientDue(line string) bool {
	if sh.orientShown || os.Getenv("CASU_SHELL_ORIENT") == "0" {
		return false
	}
	return !isTrivialLine(line) && !orientDone()
}

func (sh *shell) recordOrientPrompt(mode string) {
	record(map[string]any{"ts": time.Now().Format(time.RFC3339),
		"cmd": "casu orient (prompt)", "class": "orient-prompt",
		"mode": mode, "verdict": "valid", "exit": 0,
		"binding": "global.orient-inject", "hook": "exec.pre",
		"condition": "orient.not-received", "action": "inject-stdout",
		"doctor": sh.doctor, "tx": sh.tx})
}

// maybeOrientPrompt prints the prompt to stderr if due before line
// (interactive path); returns true if shown.
func (sh *shell) maybeOrientPrompt(line string) bool {
	if !sh.orientDue(line) {
		return false
	}
	sh.orientShown = true
	fmt.Fprint(sh.stderr, orientPrompt)
	sh.recordOrientPrompt("stderr")
	return true
}

// injectOrientOutput prepends the prompt to buffered stdout. json
// output (structured pipelines, e.g. `ls | json`) is wrapped in an
// envelope carrying orient_prompt, never corrupted with raw text.
func injectOrientOutput(out string) string {
	trimmed := strings.TrimSpace(out)
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			// exec.pre veto envelope already carries the reason
			// (incl. run casu orient); never nest it.
			if m, ok := parsed.(map[string]any); ok && m["decision"] == "deny" {
				return out
			}
			switch parsed.(type) {
			case []any, map[string]any:
				b, err := json.Marshal(map[string]any{
					"orient_prompt": strings.TrimSpace(orientPrompt),
					"data":          parsed,
				})
				if err == nil {
					return string(b) + "\n"
				}
			}
		}
	}
	return orientPrompt + out
}

// runLineOrientInject buffers the first non-trivial top-level
// non-interactive line's stdout and injects the prompt into it.
// returns handled=false when no injection is due.
func (sh *shell) runLineOrientInject(line string) (int, bool) {
	if sh.interactive || !sh.orientInject || sh.depth != 0 || !sh.orientDue(line) {
		return 0, false
	}
	sh.orientShown = true
	sh.recordOrientPrompt("stdout-inject")
	sh.ensureInit()
	saved := sh.stdout
	var buf bytes.Buffer
	sh.stdout = &buf
	code := sh.runLineInner(line)
	sh.stdout = saved
	fmt.Fprint(saved, injectOrientOutput(buf.String()))
	return code, true
}
