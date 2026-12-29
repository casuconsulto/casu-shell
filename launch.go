package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// launch banner (test flag, oz 2026-12-29): does an agent harness
// surface stdout written at shell launch, before any command runs?
// CASU_SHELL_LAUNCH_STDOUT=1 prints the banner to stdout at session
// start — interactive (before the first prompt) and -c (before the
// command, including an empty -c command). default off: the -c
// zero-pollution contract and the exec.pre orient injection
// (orient.go) are unchanged. when the banner prints it carries the
// same orient instruction, so it suppresses the duplicate orient
// prompt/injection for that session only; it never writes the
// orient marker (only a successful `casu orient` run does), and it
// prints regardless of the marker so the launch channel itself is
// what is being tested.
const launchBanner = "casu-shell: launch banner: to orient yourself to what you need to do, run: casu orient\n" +
	"casu-shell: launch banner on stdout at session start (CASU_SHELL_LAUNCH_STDOUT); unset it to disable\n"

func launchStdoutEnabled() bool {
	v := os.Getenv("CASU_SHELL_LAUNCH_STDOUT")
	return v != "" && v != "0" && !strings.EqualFold(v, "false")
}

// maybeLaunchBanner prints the banner once per session if the flag
// is on; returns true if printed.
func (sh *shell) maybeLaunchBanner() bool {
	if sh.launchBannerShown || !launchStdoutEnabled() {
		return false
	}
	sh.launchBannerShown = true
	sh.ensureInit()
	fmt.Fprint(sh.stdout, launchBanner)
	// same instruction already delivered at launch: no duplicate
	// orient prompt/injection this session. marker untouched.
	sh.orientShown = true
	record(map[string]any{"ts": time.Now().Format(time.RFC3339),
		"cmd": "casu orient (launch banner)", "class": "launch-banner",
		"mode": "launch-stdout", "verdict": "valid", "exit": 0,
		"hook": "session.start", "condition": "launch.stdout-enabled",
		"action": "inject-stdout",
		"doctor": sh.doctor, "tx": sh.tx})
	return true
}
