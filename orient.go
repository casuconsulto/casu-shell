package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// orient prompt (oz 2026-12-29): any new casu-shell instance, before
// the first command, prompts to run casu orient first. the prompt
// repeats in every new instance until casu orient actually runs that
// day: the marker is written on run, never on show, and trivial
// commands (--help, echo, pwd, ...) neither trigger nor consume it.
// interactive and -c (stderr, stdout clean), dismissible via
// CASU_SHELL_ORIENT=0, recorded.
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

// maybeOrientPrompt prints the prompt if due before line; returns
// true if shown. showing never writes the marker.
func (sh *shell) maybeOrientPrompt(line string) bool {
	if sh.orientShown || os.Getenv("CASU_SHELL_ORIENT") == "0" {
		return false
	}
	if isTrivialLine(line) || orientDone() {
		return false
	}
	sh.orientShown = true
	fmt.Fprint(sh.stderr, orientPrompt)
	record(map[string]any{"ts": time.Now().Format(time.RFC3339),
		"cmd": "casu orient (prompt)", "class": "orient-prompt",
		"verdict": "valid", "exit": 0, "doctor": sh.doctor, "tx": sh.tx})
	return true
}
