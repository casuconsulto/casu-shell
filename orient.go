package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
// the first command, prompts to run casu orient first. receipt scope
// is the shell session / agent instance, never the day: a subagent
// (fresh agent instance) or a fresh shell with no session id starts
// unoriented even if another session oriented minutes ago. session
// id resolution: CASU_SHELL_SESSION_ID (explicit, exported to
// children so nested shells/shims/casu orient share the session),
// else JARVIS_SESSION_ID (runtime per-agent-instance id; subagents
// get a fresh one), else a generated per-process id. receipt file:
// ~/.cache/casu-shell/orient-sessions/<sha256(session id)>, written
// on run, never on show; trivial commands (--help, echo, pwd, ...)
// neither trigger nor consume it. CASU_SHELL_ORIENT_MARKER pins an
// exact receipt file (tests/toy), CASU_SHELL_ORIENT_SESSION_DIR
// relocates the receipt directory.
// interactive: stderr before the command. non-interactive (-c,
// script, piped stdin): agent exec harnesses surface stdout as the
// command result and stderr is easily missed, so the first
// non-trivial command's stdout is buffered and the prompt prepended
// to it. phase 6 (docs/cash.md section 6): pipeline or structured
// (json) stdout is data another program consumes, so injection
// skips it entirely -- no prompt text, no envelope wrapping -- and
// defers to the next eligible plain command (next invocation in
// the session; never mid-script).
// dismissible via CASU_SHELL_ORIENT=0, recorded.
const orientPrompt = "casu-shell: to orient yourself to what you need to do, run: casu orient\n" +
	"casu-shell: repeats each new session until casu orient runs in this session; CASU_SHELL_ORIENT=0 dismisses\n"

// resolveSessionID: explicit env, else runtime agent-instance id,
// else a fresh per-process id (new shell = new session).
func resolveSessionID() string {
	if v := os.Getenv("CASU_SHELL_SESSION_ID"); v != "" {
		return v
	}
	if v := os.Getenv("JARVIS_SESSION_ID"); v != "" {
		return v
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("shell-%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	return fmt.Sprintf("shell-%d-%s", os.Getpid(), hex.EncodeToString(b[:]))
}

// orientReceiptPath: receipt file for a session. session id is
// hashed into the filename so arbitrary env values cannot traverse.
// mirrors casu src/orient-receipt.js exactly.
func orientReceiptPath(sessionID string) string {
	if v := os.Getenv("CASU_SHELL_ORIENT_MARKER"); v != "" {
		return v
	}
	dir := os.Getenv("CASU_SHELL_ORIENT_SESSION_DIR")
	if dir == "" {
		dir = filepath.Join(effectiveHome(), ".cache/casu-shell/orient-sessions")
	}
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(dir, hex.EncodeToString(sum[:]))
}

func orientReceiptDone(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	_, err := os.Stat(orientReceiptPath(sessionID))
	return err == nil
}

func writeOrientReceipt(sessionID string) {
	if sessionID == "" {
		return
	}
	path := orientReceiptPath(sessionID)
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(sessionID+"\n"+time.Now().Format(time.RFC3339)+"\n"), 0o600)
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

// sessionID resolves this shell's session identity. explicit env
// wins on every call (export CASU_SHELL_SESSION_ID re-scopes the
// session); otherwise the resolved id is cached per shell.
func (sh *shell) sessionID() string {
	if v := os.Getenv("CASU_SHELL_SESSION_ID"); v != "" {
		sh.session = v
		return v
	}
	if sh.session == "" {
		sh.session = resolveSessionID()
	}
	return sh.session
}

// orientReceipt: this session has run casu orient (in-memory, or
// receipt file written by casu orient / an earlier shell invocation
// of the same agent instance).
func (sh *shell) orientReceipt() bool {
	return sh.orientDoneSession || orientReceiptDone(sh.sessionID())
}

// markOrientRun writes this session's receipt; called only when
// casu orient actually ran successfully in this session.
func (sh *shell) markOrientRun() {
	sh.orientDoneSession = true
	writeOrientReceipt(sh.sessionID())
}

// orientDue: prompt owed before line. showing never writes the
// receipt; only a successful casu orient run in this session does.
func (sh *shell) orientDue(line string) bool {
	if sh.orientShown || os.Getenv("CASU_SHELL_ORIENT") == "0" {
		return false
	}
	return !isTrivialLine(line) && !sh.orientReceipt()
}

func (sh *shell) recordOrientPrompt(mode string) {
	record(map[string]any{"ts": time.Now().Format(time.RFC3339),
		"cmd": "casu orient (prompt)", "class": "orient-prompt",
		"mode": mode, "verdict": "valid", "exit": 0,
		"binding": "global.orient-inject", "hook": "exec.pre",
		"condition": "orient.not-received", "action": "inject-stdout",
		"session": sh.sessionID(),
		"doctor":  sh.doctor, "tx": sh.tx})
}

// interactiveBanner: a fresh interactive/login cash session says
// check casu orient at startup (oz dec 29: any new shell should
// say it), stderr only so stdout stays clean, once per session
// until casu orient runs in it. showing writes no receipt; the
// banner is the orient prompt for this session, so the
// before-first-command prompt does not duplicate it.
const interactiveBanner = "casu-shell is the login shell; check casu orient\n"

func (sh *shell) maybeInteractiveBanner(w io.Writer) bool {
	if sh.orientShown || os.Getenv("CASU_SHELL_ORIENT") == "0" ||
		sh.orientReceipt() {
		return false
	}
	sh.orientShown = true
	fmt.Fprint(w, interactiveBanner)
	sh.recordOrientPrompt("interactive-banner")
	return true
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

// isDenyEnvelope: exec.pre veto envelope already carries the
// reason (incl. run casu orient); emitting it clean counts as
// the prompt shown for this session.
func isDenyEnvelope(out string) bool {
	var parsed any
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed) != nil {
		return false
	}
	m, ok := parsed.(map[string]any)
	return ok && m["decision"] == "deny"
}

// isStructuredJSONOutput: whole stdout is one json array/object,
// i.e. data a consumer parses (ls | json, cat x.json, --json).
func isStructuredJSONOutput(out string) bool {
	trimmed := strings.TrimSpace(out)
	if !strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var parsed any
	if json.Unmarshal([]byte(trimmed), &parsed) != nil {
		return false
	}
	switch parsed.(type) {
	case []any, map[string]any:
		return true
	}
	return false
}

// orientEligible: syntactic phase-6 gate. a pipeline anywhere in
// the invocation (outside a function definition, which does not
// run), a background job, stdout redirected away, a structured
// object builtin (json/count/where), or eval/source/exec (script
// stdout, gate at invocation never mid-script) makes the whole
// invocation ineligible: prompt defers, stdout stays clean.
// parse failure defers too; the real run reports the syntax error
// unpolluted.
func (sh *shell) orientEligible(line string) bool {
	prog, err := parseProgramOpts(line, sh)
	if err != nil {
		return false
	}
	return nodeOrientEligible(prog)
}

func nodeOrientEligible(n node) bool {
	switch v := n.(type) {
	case *pipeNode, *bgNode:
		return false
	case *funcDefNode:
		return true // body does not run at definition
	case *simpleNode:
		if _, ok := v.redir[">"]; ok {
			return false
		}
		if _, ok := v.redir[">>"]; ok {
			return false
		}
		if v.stdoutToErr {
			return false
		}
		for _, w := range v.words {
			if k, _, ok := rawAssignment(w); ok && validName(k) {
				continue
			}
			switch filepath.Base(strings.Trim(w, "'\"")) {
			case "json", "count", "where", "eval", "source", ".", "exec":
				return false
			}
			break
		}
		return true
	case *redirNode:
		if _, ok := v.redir[">"]; ok {
			return false
		}
		if _, ok := v.redir[">>"]; ok {
			return false
		}
		if v.stdoutToErr {
			return false
		}
		return nodeOrientEligible(v.body)
	case *listNode:
		for _, item := range v.items {
			if !nodeOrientEligible(item) {
				return false
			}
		}
	case *andOrNode:
		if !nodeOrientEligible(v.first) {
			return false
		}
		for _, r := range v.rest {
			if !nodeOrientEligible(r.n) {
				return false
			}
		}
	case *negNode:
		return nodeOrientEligible(v.body)
	case *subshellNode:
		return nodeOrientEligible(v.body)
	case *groupNode:
		return nodeOrientEligible(v.body)
	case *ifNode:
		return nodeOrientEligible(v.cond) && nodeOrientEligible(v.then) &&
			(v.els == nil || nodeOrientEligible(v.els))
	case *forNode:
		return nodeOrientEligible(v.body)
	case *whileNode:
		return nodeOrientEligible(v.cond) && nodeOrientEligible(v.body)
	case *arithForNode:
		return nodeOrientEligible(v.body)
	case *caseNode:
		for _, arm := range v.arms {
			if arm.body != nil && !nodeOrientEligible(arm.body) {
				return false
			}
		}
	}
	return true
}

// runLineOrientInject buffers the first eligible non-trivial
// top-level non-interactive invocation's stdout and prepends the
// prompt. pipeline/structured stdout (phase 6) runs clean and
// unshown, deferring the prompt to the next eligible plain
// command. returns handled=false when no injection is due or
// the invocation is ineligible (caller runs it normally).
func (sh *shell) runLineOrientInject(line string) (int, bool) {
	if sh.interactive || !sh.orientInject || sh.depth != 0 || !sh.orientDue(line) {
		return 0, false
	}
	if !sh.orientEligible(line) {
		return 0, false
	}
	sh.ensureInit()
	sh.emitStructured = false
	saved := sh.stdout
	var buf bytes.Buffer
	sh.stdout = &buf
	code := sh.runLineInner(line)
	sh.stdout = saved
	out := buf.String()
	switch {
	case isDenyEnvelope(out):
		sh.orientShown = true
		sh.recordOrientPrompt("stdout-inject")
		fmt.Fprint(saved, out)
	case isStructuredJSONOutput(out) || sh.emitStructured:
		// structured data: clean, unshown, defer to next plain
		fmt.Fprint(saved, out)
	default:
		sh.orientShown = true
		sh.recordOrientPrompt("stdout-inject")
		fmt.Fprint(saved, orientPrompt+out)
	}
	return code, true
}
