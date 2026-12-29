package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// orient prompt (oz 2026-12-29): any new casu-shell instance, before
// the first command, prompts to run casu orient first. once per day
// per home (marker file), interactive and -c (stderr, stdout clean),
// dismissible via CASU_SHELL_ORIENT=0, recorded.
const orientPrompt = "casu-shell: to orient yourself to what you need to do, run: casu orient\n" +
	"casu-shell: shown once a day before the first command; CASU_SHELL_ORIENT=0 dismisses\n"

func orientMarker(now time.Time) string {
	if v := os.Getenv("CASU_SHELL_ORIENT_MARKER"); v != "" {
		return v
	}
	return filepath.Join(effectiveHome(), ".cache/casu-shell",
		"orient-"+now.Format("2006-01-02"))
}

// maybeOrientPrompt prints the prompt if due; returns true if shown.
func (sh *shell) maybeOrientPrompt() bool {
	if sh.orientShown || os.Getenv("CASU_SHELL_ORIENT") == "0" {
		return false
	}
	sh.orientShown = true
	marker := orientMarker(time.Now())
	if _, err := os.Stat(marker); err == nil {
		return false
	}
	fmt.Fprint(sh.stderr, orientPrompt)
	os.MkdirAll(filepath.Dir(marker), 0o755)
	os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	record(map[string]any{"ts": time.Now().Format(time.RFC3339),
		"cmd": "casu orient (prompt)", "class": "orient-prompt",
		"verdict": "valid", "exit": 0, "doctor": sh.doctor, "tx": sh.tx})
	return true
}
