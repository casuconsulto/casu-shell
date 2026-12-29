package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// exec.pre veto (spec tx-lifecycle): shell-cheap bindings evaluate
// condition+action before a command runs; action returns allow, or
// deny+reason+remedy. deny prevents execution entirely (no redirect
// target touched), reason surfaces as a structured envelope on
// stdout — stdout is what agent harnesses return as command output —
// exit 126, firing recorded. first deny wins.
//
// bindings mirror casu src/tx-lifecycle.js GLOBAL_BINDINGS; the go
// adapter evaluates them locally because a casu cli round-trip
// (~300ms node startup) blows the 50ms shell-cheap budget. casu
// `lifecycle exec-pre` is the same protocol for external callers.
type veto struct {
	Binding string `json:"binding"`
	Reason  string `json:"reason"`
	Remedy  string `json:"remedy,omitempty"`
	Doc     string `json:"doc,omitempty"`
}

func (v *veto) envelope(cmd, class, doctor, tx string) map[string]any {
	return map[string]any{
		"hook": "exec.pre", "decision": "deny", "allow": false, "exit": 126,
		"command": cmd, "class": class, "binding": v.Binding,
		"reason": v.Reason, "remedy": v.Remedy, "doc": v.Doc,
		"doctor": doctor, "tx": tx,
	}
}

func (v *veto) json(cmd, class, doctor, tx string) string {
	b, _ := json.Marshal(v.envelope(cmd, class, doctor, tx))
	return string(b) + "\n"
}

// evaluateVeto runs the exec.pre bindings in declaration order.
// stateChanging comes from the transition table class; unknown class
// is itself a deny (no transition entry, fail loud). orientReceipt
// is scoped to the caller's shell session / agent instance.
func evaluateVeto(table *transitionTable, class string, args []string, doctor, tx string, orientReceipt bool) *veto {
	if table == nil {
		return nil
	}
	cls, known := table.Classes[class]
	if !known {
		return &veto{Binding: "global.transition-table",
			Reason: fmt.Sprintf("unknown command class %q: no transition binding", class),
			Remedy: "check casu lifecycle bindings for the class table",
			Doc:    "kb/conventions-process.md"}
	}
	if !cls.StateChanging {
		return nil
	}
	// global.orient-receipt: orient.not-received + refuse.
	// CASU_SHELL_ORIENT=0 is the standing explicit dismissal.
	if os.Getenv("CASU_SHELL_ORIENT") != "0" && !orientReceipt {
		return &veto{Binding: "global.orient-receipt",
			Reason: "orient receipt required before state-changing command (this session has not run casu orient)",
			Remedy: "run casu orient in this session, then retry the command",
			Doc:    "kb/conventions-process.md"}
	}
	// global.doctor-ok: doctor red + refuse.
	if doctor == "red" {
		return &veto{Binding: "global.doctor-ok",
			Reason: "doctor red: state-changing command refused",
			Remedy: "run casu errors list; fix or acknowledge the red kinds, then retry",
			Doc:    "kb/conventions-process.md"}
	}
	// global.destructive-verify: rm while doctor not ok + refuse.
	if class == "rm" && doctor != "ok" {
		return &veto{Binding: "global.destructive-verify",
			Reason: "destructive verify-first: doctor not ok, rm refused",
			Remedy: "verify the target and doctor state (casu doctor), then retry",
			Doc:    "kb/conventions-process.md"}
	}
	// transition bindings: exec.pre lifecycle bindings generated
	// into transitions.json; table rows are their generated view.
	if ok, msg := table.validate(class, doctor, tx); !ok {
		return &veto{Binding: "transition." + class,
			Reason: msg,
			Remedy: "open a transaction (casu tx open) or fix doctor state, then retry",
			Doc:    cls.Doc}
	}
	return nil
}

// denyCommand records the firing and returns the envelope value.
// envelope goes to stdout via emitVeto, never through a redirect.
func (sh *shell) denyCommand(v *veto, args []string, class string, start time.Time) (value, int) {
	cmd := strings.Join(args, " ")
	fmt.Fprintln(sh.stderr, "casu-shell: refused:", v.Reason)
	record(map[string]any{"ts": start.Format(time.RFC3339), "cmd": cmd,
		"class": class, "verdict": "refused", "decision": "deny",
		"hook": "exec.pre", "binding": v.Binding, "reason": v.Reason,
		"remedy": v.Remedy, "doc": v.Doc, "exit": 126,
		"session": sh.sessionID(),
		"doctor": sh.doctor, "tx": sh.tx})
	sh.lastExit = 126
	sh.lastCmd, sh.lastClass, sh.lastCmdExit = cmd, class, 126
	env := v.envelope(cmd, class, sh.doctor, sh.tx)
	env["session"] = sh.sessionID()
	b, _ := json.Marshal(env)
	return value{[]map[string]any{env}, string(b) + "\n", "veto"}, 126
}
