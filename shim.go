package main

// PATH shims: exec tool runs bash, bypassing login shell. multi-call
// binary: argv0 in shimNames (symlinks in ~/.local/bin ahead on PATH
// via BASH_ENV) classifies, transition-validates, surfaces conventions
// once per class, records, then execs the real binary. refusal 126.
// bypasses remaining: absolute-path invocation, env -i / PATH reset,
// direct syscall from other programs — doctor detects recorded
// absolute-path state-changing commands (casu shell_bypass).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var shimNames = map[string]bool{"git": true, "ssh": true, "rm": true, "scp": true, "rsync": true}

func realBinary(name string) string {
	if v := os.Getenv("CASU_SHELL_REAL_" + strings.ToUpper(name)); v != "" {
		return v
	}
	self, _ := os.Executable()
	selfInfo, _ := os.Stat(self)
	localBin := filepath.Join(effectiveHome(), ".local/bin")
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || dir == localBin {
			continue
		}
		cand := filepath.Join(dir, name)
		info, err := os.Stat(cand)
		if err != nil || info.Mode()&0o111 == 0 {
			continue
		}
		if selfInfo != nil && os.SameFile(info, selfInfo) {
			continue
		}
		return cand
	}
	for _, cand := range []string{"/usr/bin/" + name, "/bin/" + name} {
		if info, err := os.Stat(cand); err == nil && info.Mode()&0o111 != 0 {
			if selfInfo == nil || !os.SameFile(info, selfInfo) {
				return cand
			}
		}
	}
	return ""
}

// surfaceOnce prints gate conventions once per class per hour
// (marker mtime), stderr only. CASU_SHELL_CONVENTIONS=0 disables.
func surfaceOnce(class string) {
	if os.Getenv("CASU_SHELL_CONVENTIONS") == "0" {
		return
	}
	typ, ok := classConventions[class]
	if !ok {
		return
	}
	marker := filepath.Join(effectiveHome(), ".cache/casu-shell/surfaced-"+class)
	if info, err := os.Stat(marker); err == nil && time.Since(info.ModTime()) < time.Hour {
		return
	}
	os.MkdirAll(filepath.Dir(marker), 0o755)
	os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339)), 0o600)
	sh := &shell{stderr: os.Stderr, interactive: true, surfaced: map[string]bool{}}
	_ = typ
	sh.surfaceConventions(class)
}

func runShim(name string, args []string) int {
	real := realBinary(name)
	if real == "" {
		fmt.Fprintf(os.Stderr, "casu-shell shim: real %s not found on PATH\n", name)
		return 127
	}
	// recursion guard: casu cli / conventions subprocesses pass through
	if os.Getenv("CASU_SHELL_SHIM_ACTIVE") == "1" {
		return execReal(real, name, args)
	}
	os.Setenv("CASU_SHELL_SHIM_ACTIVE", "1")
	full := append([]string{name}, args...)
	class := classify(&command{args: full})
	table, err := loadTable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "casu-shell shim: transition table:", err)
		return 2
	}
	st := fetchState()
	start := time.Now()
	if cls, ok := table.Classes[class]; ok && cls.StateChanging {
		surfaceOnce(class)
		if v := evaluateVeto(table, class, full, st.Doctor, st.Tx, orientReceiptDone(resolveSessionID())); v != nil {
			fmt.Fprintln(os.Stderr, "casu-shell: refused:", v.Reason)
			fmt.Fprint(os.Stdout, v.json(strings.Join(full, " "), class, st.Doctor, st.Tx))
			record(map[string]any{"ts": start.Format(time.RFC3339), "cmd": strings.Join(full, " "),
				"class": class, "verdict": "refused", "decision": "deny",
				"hook": "exec.pre", "binding": v.Binding, "reason": v.Reason,
				"remedy": v.Remedy, "doc": v.Doc,
				"exit": 126, "doctor": st.Doctor, "tx": st.Tx, "via": "shim"})
			return 126
		}
	}
	record(map[string]any{"ts": start.Format(time.RFC3339), "cmd": strings.Join(full, " "),
		"class": class, "verdict": "valid", "doctor": st.Doctor, "tx": st.Tx, "via": "shim"})
	return execReal(real, name, args)
}

func execReal(real, name string, args []string) int {
	err := syscall.Exec(real, append([]string{name}, args...), os.Environ())
	fmt.Fprintf(os.Stderr, "casu-shell shim: exec %s: %v\n", real, err)
	return 127
}
