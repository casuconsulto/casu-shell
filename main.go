// casu-shell: posix-surface shell, structured-object pipelines,
// every command classified, transition-validated, recorded.
// slice 1: parser subset, executor, enrichers, casu transition table.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---------- lexer / parser ----------

type token struct{ kind, val string } // word | op

func lex(s string) ([]token, error) {
	var toks []token
	var cur strings.Builder
	has := false
	flush := func() {
		if has {
			toks = append(toks, token{"word", cur.String()})
			cur.Reset()
			has = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			flush()
		case c == '\'':
			has = true
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, fmt.Errorf("unterminated single quote")
			}
			cur.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			has = true
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				if s[i] == '$' {
					v, n := expandAt(s[i:])
					cur.WriteString(v)
					i += n - 1
				} else {
					cur.WriteByte(s[i])
				}
				i++
			}
			if i >= len(s) {
				return nil, fmt.Errorf("unterminated double quote")
			}
		case c == '$':
			has = true
			v, n := expandAt(s[i:])
			cur.WriteString(v)
			i += n - 1
		case c == '\\' && i+1 < len(s):
			has = true
			i++
			cur.WriteByte(s[i])
		case strings.HasPrefix(s[i:], "&&") || strings.HasPrefix(s[i:], "||") ||
			strings.HasPrefix(s[i:], ">>") || strings.HasPrefix(s[i:], "2>&1") ||
			strings.HasPrefix(s[i:], "2>"):
			flush()
			op := s[i : i+2]
			if strings.HasPrefix(s[i:], "2>&1") {
				op = "2>&1"
			}
			toks = append(toks, token{"op", op})
			i += len(op) - 1
		case c == '|' || c == ';' || c == '>' || c == '<':
			flush()
			toks = append(toks, token{"op", string(c)})
		case c == '#':
			flush()
			return toks, nil
		case c == '~' && !has && (i+1 >= len(s) || s[i+1] == '/' || s[i+1] == ' '):
			has = true
			cur.WriteString(os.Getenv("HOME"))
		default:
			has = true
			cur.WriteByte(c)
		}
	}
	flush()
	return toks, nil
}

func expandAt(s string) (string, int) {
	if strings.HasPrefix(s, "${") {
		j := strings.IndexByte(s, '}')
		if j > 0 {
			return os.Getenv(s[2:j]), j + 1
		}
	}
	i := 1
	for i < len(s) && (s[i] == '_' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9') {
		i++
	}
	if i == 1 {
		return "$", 1
	}
	return os.Getenv(s[1:i]), i
}

type command struct {
	env         map[string]string
	args        []string
	redirect    map[string]string // > >> < 2>
	mergeErr    bool
	clobber     bool
	stdoutToErr bool
	heredoc     string
	hasHeredoc  bool
}
type pipeline struct{ cmds []*command }
type sequence struct {
	pipe *pipeline
	op   string // && || ; following connector to next
}

func parse(s string) ([]sequence, error) {
	toks, err := lex(s)
	if err != nil {
		return nil, err
	}
	var seqs []sequence
	cur := &pipeline{}
	cmd := &command{env: map[string]string{}, redirect: map[string]string{}}
	endCmd := func() {
		if len(cmd.args) > 0 || len(cmd.env) > 0 {
			cur.cmds = append(cur.cmds, cmd)
		}
		cmd = &command{env: map[string]string{}, redirect: map[string]string{}}
	}
	endPipe := func(op string) {
		endCmd()
		if len(cur.cmds) > 0 {
			seqs = append(seqs, sequence{cur, op})
		}
		cur = &pipeline{}
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == "word" {
			if len(cmd.args) == 0 {
				if k, v, ok := strings.Cut(t.val, "="); ok && validName(k) {
					cmd.env[k] = v
					continue
				}
			}
			cmd.args = append(cmd.args, t.val)
			continue
		}
		switch t.val {
		case "|":
			endCmd()
		case "&&", "||", ";":
			endPipe(t.val)
		case ">", ">>", "<", "2>":
			if i+1 >= len(toks) {
				return nil, fmt.Errorf("redirect %s missing target", t.val)
			}
			i++
			cmd.redirect[t.val] = toks[i].val
		case "2>&1":
			cmd.mergeErr = true
		default:
			return nil, fmt.Errorf("unknown operator %q", t.val)
		}
	}
	endPipe("")
	return seqs, nil
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r != '_' && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') && !(i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// ---------- classification + transitions ----------

func classify(cmd *command) string {
	if len(cmd.args) == 0 {
		return "read"
	}
	a := cmd.args
	base := filepath.Base(a[0])
	switch {
	case base == "git" && gitSubcommand(a) == "push":
		return "git-push"
	case base == "git" && gitWriteSubcommand(gitSubcommand(a)):
		return "write"
	case base == "ssh" || base == "scp" || base == "rsync":
		return "ssh"
	case strings.Contains(a[0], "driver") || a[0] == "deploy":
		return "deploy"
	case strings.Contains(a[0], "dns"):
		return "dns"
	case base == "rm":
		return "rm"
	case len(cmd.redirect) > 0 && (cmd.redirect[">"] != "" || cmd.redirect[">>"] != ""):
		return "write"
	case isWriteCmd(a[0]):
		return "write"
	default:
		return "read"
	}
}

// gitSubcommand skips global options (git -C dir push, git -c k=v push).
func gitSubcommand(a []string) string {
	for i := 1; i < len(a); i++ {
		switch a[i] {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace":
			i++
		default:
			if strings.HasPrefix(a[i], "-") {
				continue
			}
			return a[i]
		}
	}
	return ""
}

// gitStatusPorcelain: only machine-readable status enriches.
// plain `git status` human output stays text verbatim (enriching it
// garbled lines into status/path fields).
func gitStatusPorcelain(a []string) bool {
	for _, arg := range a {
		if arg == "--porcelain" || strings.HasPrefix(arg, "--porcelain=") ||
			arg == "-s" || arg == "--short" {
			return true
		}
	}
	return false
}

func gitWriteSubcommand(sub string) bool {
	switch sub {
	case "add", "commit", "checkout", "switch", "merge", "rebase",
		"stash", "reset", "rm", "mv", "init", "clone", "fetch",
		"pull", "tag":
		return true
	}
	return false
}

func isWriteCmd(s string) bool {
	switch filepath.Base(s) {
	case "cp", "mv", "mkdir", "touch", "chmod", "chown", "tee", "dd", "ln", "sed", "install":
		return true
	}
	return false
}

type transitionTable struct {
	Classes map[string]struct {
		StateChanging bool   `json:"state_changing"`
		Doc           string `json:"doc"`
	} `json:"classes"`
	Transitions []struct {
		Class  string `json:"class"`
		Doctor string `json:"doctor"`
		Tx     string `json:"tx"`
		Valid  bool   `json:"valid"`
	} `json:"transitions"`
	// Bindings: generated exec.pre lifecycle bindings (casu
	// tx-lifecycle TRANSITION_BINDINGS). shell veto consumes these;
	// Transitions rows are the generated view of the same bindings.
	Bindings []struct {
		ID             string `json:"id"`
		Hook           string `json:"hook"`
		Class          string `json:"class"`
		Action         string `json:"action"`
		Doc            string `json:"doc"`
		RequiresDoctor string `json:"requires_doctor"`
		RequiresTx     string `json:"requires_tx"`
	} `json:"bindings"`
	DefaultValid bool `json:"default_valid"`
}

// effectiveHome: $HOME normally; if it has no casu checkout but
// /home/hatch does (root login shell, passwd home /root, workspace
// /home/hatch), use /home/hatch so state/table/log resolve.
func effectiveHome() string {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = os.Getenv("HOME")
	}
	if _, err := os.Stat(filepath.Join(home, "workspace/casu/transitions.json")); err == nil {
		return home
	}
	if _, err := os.Stat("/home/hatch/workspace/casu/transitions.json"); err == nil {
		return "/home/hatch"
	}
	return home
}

// embedded fallback mirrors generated casu transitions.json v2 (bindings). used only when
// no table file is found: a login shell must start even if the casu
// checkout is gone; refusal semantics stay (doctor unknown => write
// valid, git-push/ssh/deploy/dns/rm refused without ok+open).
const fallbackTableJSON = `{"version":2,"generated":true,"comment":"generated from exec.pre lifecycle bindings (tx-lifecycle.js TRANSITION_BINDINGS + global orient/doctor/destructive); do not hand-edit. unknown class fails loud.","classes":{"read":{"state_changing":false,"doc":"kb/conventions-process.md"},"write":{"state_changing":true,"doc":"kb/conventions-process.md"},"git-push":{"state_changing":true,"doc":"kb/conventions-git-ssh.md","requiresTx":true},"ssh":{"state_changing":true,"doc":"kb/conventions-git-ssh.md","requiresTx":true},"deploy":{"state_changing":true,"doc":"kb/conventions-deploy.md","requiresTx":true},"dns":{"state_changing":true,"doc":"kb/dns.md","requiresTx":true},"rm":{"state_changing":true,"doc":"kb/conventions-process.md","requiresTx":true,"destructive":true}},"default_valid":false,"bindings":[{"id":"transition.read","hook":"exec.pre","class":"read","conditions":[{"id":"command.class","params":{"name":"read"}}],"action":"allow","doc":"kb/conventions-process.md","requires_doctor":"*","requires_tx":"*"},{"id":"transition.write","hook":"exec.pre","class":"write","conditions":[{"all":[{"id":"command.class","params":{"name":"write"}},"doctor.red"]}],"action":"refuse","doc":"kb/conventions-process.md","requires_doctor":"not-red","requires_tx":"*"},{"id":"transition.git-push","hook":"exec.pre","class":"git-push","conditions":[{"all":[{"id":"command.class","params":{"name":"git-push"}},{"not":{"all":["doctor.ok","tx.open"]}}]}],"action":"refuse","doc":"kb/conventions-git-ssh.md","requires_doctor":"ok","requires_tx":"open"},{"id":"transition.ssh","hook":"exec.pre","class":"ssh","conditions":[{"all":[{"id":"command.class","params":{"name":"ssh"}},{"not":{"all":["doctor.ok","tx.open"]}}]}],"action":"refuse","doc":"kb/conventions-git-ssh.md","requires_doctor":"ok","requires_tx":"open"},{"id":"transition.deploy","hook":"exec.pre","class":"deploy","conditions":[{"all":[{"id":"command.class","params":{"name":"deploy"}},{"not":{"all":["doctor.ok","tx.open"]}}]}],"action":"refuse","doc":"kb/conventions-deploy.md","requires_doctor":"ok","requires_tx":"open"},{"id":"transition.dns","hook":"exec.pre","class":"dns","conditions":[{"all":[{"id":"command.class","params":{"name":"dns"}},{"not":{"all":["doctor.ok","tx.open"]}}]}],"action":"refuse","doc":"kb/dns.md","requires_doctor":"ok","requires_tx":"open"},{"id":"transition.rm","hook":"exec.pre","class":"rm","conditions":[{"all":[{"id":"command.class","params":{"name":"rm"}},{"not":{"all":["doctor.ok","tx.open"]}}]}],"action":"refuse","doc":"kb/conventions-process.md","requires_doctor":"ok","requires_tx":"open"}],"transitions":[{"class":"read","doctor":"ok","tx":"open","valid":true,"binding":"transition.read"},{"class":"read","doctor":"ok","tx":"closed","valid":true,"binding":"transition.read"},{"class":"read","doctor":"unknown","tx":"open","valid":true,"binding":"transition.read"},{"class":"read","doctor":"unknown","tx":"closed","valid":true,"binding":"transition.read"},{"class":"read","doctor":"red","tx":"open","valid":true,"binding":"transition.read"},{"class":"read","doctor":"red","tx":"closed","valid":true,"binding":"transition.read"},{"class":"write","doctor":"ok","tx":"open","valid":true,"binding":"transition.write"},{"class":"write","doctor":"ok","tx":"closed","valid":true,"binding":"transition.write"},{"class":"write","doctor":"unknown","tx":"open","valid":true,"binding":"transition.write"},{"class":"write","doctor":"unknown","tx":"closed","valid":true,"binding":"transition.write"},{"class":"write","doctor":"red","tx":"open","valid":false,"binding":"global.doctor-ok"},{"class":"write","doctor":"red","tx":"closed","valid":false,"binding":"global.doctor-ok"},{"class":"git-push","doctor":"ok","tx":"open","valid":true,"binding":"transition.git-push"},{"class":"git-push","doctor":"ok","tx":"closed","valid":false,"binding":"transition.git-push"},{"class":"git-push","doctor":"unknown","tx":"open","valid":false,"binding":"transition.git-push"},{"class":"git-push","doctor":"unknown","tx":"closed","valid":false,"binding":"transition.git-push"},{"class":"git-push","doctor":"red","tx":"open","valid":false,"binding":"global.doctor-ok"},{"class":"git-push","doctor":"red","tx":"closed","valid":false,"binding":"global.doctor-ok"},{"class":"ssh","doctor":"ok","tx":"open","valid":true,"binding":"transition.ssh"},{"class":"ssh","doctor":"ok","tx":"closed","valid":false,"binding":"transition.ssh"},{"class":"ssh","doctor":"unknown","tx":"open","valid":false,"binding":"transition.ssh"},{"class":"ssh","doctor":"unknown","tx":"closed","valid":false,"binding":"transition.ssh"},{"class":"ssh","doctor":"red","tx":"open","valid":false,"binding":"global.doctor-ok"},{"class":"ssh","doctor":"red","tx":"closed","valid":false,"binding":"global.doctor-ok"},{"class":"deploy","doctor":"ok","tx":"open","valid":true,"binding":"transition.deploy"},{"class":"deploy","doctor":"ok","tx":"closed","valid":false,"binding":"transition.deploy"},{"class":"deploy","doctor":"unknown","tx":"open","valid":false,"binding":"transition.deploy"},{"class":"deploy","doctor":"unknown","tx":"closed","valid":false,"binding":"transition.deploy"},{"class":"deploy","doctor":"red","tx":"open","valid":false,"binding":"global.doctor-ok"},{"class":"deploy","doctor":"red","tx":"closed","valid":false,"binding":"global.doctor-ok"},{"class":"dns","doctor":"ok","tx":"open","valid":true,"binding":"transition.dns"},{"class":"dns","doctor":"ok","tx":"closed","valid":false,"binding":"transition.dns"},{"class":"dns","doctor":"unknown","tx":"open","valid":false,"binding":"transition.dns"},{"class":"dns","doctor":"unknown","tx":"closed","valid":false,"binding":"transition.dns"},{"class":"dns","doctor":"red","tx":"open","valid":false,"binding":"global.doctor-ok"},{"class":"dns","doctor":"red","tx":"closed","valid":false,"binding":"global.doctor-ok"},{"class":"rm","doctor":"ok","tx":"open","valid":true,"binding":"transition.rm"},{"class":"rm","doctor":"ok","tx":"closed","valid":false,"binding":"transition.rm"},{"class":"rm","doctor":"unknown","tx":"open","valid":false,"binding":"global.destructive-verify"},{"class":"rm","doctor":"unknown","tx":"closed","valid":false,"binding":"global.destructive-verify"},{"class":"rm","doctor":"red","tx":"open","valid":false,"binding":"global.doctor-ok"},{"class":"rm","doctor":"red","tx":"closed","valid":false,"binding":"global.doctor-ok"}]}`

func loadTable() (*transitionTable, error) {
	if path := os.Getenv("CASU_SHELL_TRANSITIONS"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var t transitionTable
		return &t, json.Unmarshal(b, &t)
	}
	candidates := []string{
		filepath.Join(effectiveHome(), "workspace/casu/transitions.json"),
		"/home/hatch/workspace/casu/transitions.json",
	}
	if exe, err := os.Executable(); err == nil {
		// ~/.local/bin/casu-shell -> ~/workspace/casu/transitions.json
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "..", "..", "workspace/casu/transitions.json"))
	}
	for _, path := range candidates {
		if b, err := os.ReadFile(path); err == nil {
			var t transitionTable
			if json.Unmarshal(b, &t) == nil {
				return &t, nil
			}
		}
	}
	var t transitionTable
	return &t, json.Unmarshal([]byte(fallbackTableJSON), &t)
}

func (t *transitionTable) validate(class, doctor, tx string) (bool, string) {
	cls, ok := t.Classes[class]
	if !ok {
		return false, fmt.Sprintf("unknown command class %q: no transition table entry (casu transitions.json)", class)
	}
	for _, b := range t.Bindings {
		if b.Class != class || b.Hook != "exec.pre" {
			continue
		}
		if b.Action == "allow" {
			return true, ""
		}
		doctorOk := b.RequiresDoctor == "*" || b.RequiresDoctor == doctor ||
			(b.RequiresDoctor == "not-red" && doctor != "red")
		txOk := b.RequiresTx == "*" || b.RequiresTx == tx
		if doctorOk && txOk {
			return true, ""
		}
		return false, fmt.Sprintf("invalid transition: class=%s doctor=%s tx=%s — see casu %s", class, doctor, tx, cls.Doc)
	}
	for _, tr := range t.Transitions {
		if tr.Class == class && (tr.Doctor == "*" || tr.Doctor == doctor) && (tr.Tx == "*" || tr.Tx == tx) {
			if tr.Valid {
				return true, ""
			}
			return false, fmt.Sprintf("invalid transition: class=%s doctor=%s tx=%s — see casu %s", class, doctor, tx, cls.Doc)
		}
	}
	if t.DefaultValid {
		return true, ""
	}
	return false, fmt.Sprintf("invalid transition: class=%s doctor=%s tx=%s (no valid entry) — see casu %s", class, doctor, tx, cls.Doc)
}

// ---------- objects + enrichment ----------

type value struct {
	objects []map[string]any // nil = text
	text    string
	kind    string // enriched kind or "text"
}

// lsColumns is the display order for ls-entry objects; render aligns
// them tabular, one line per entry. pipeline objects are untouched.
var lsColumns = []string{"mode", "links", "owner", "group", "size", "modified", "name", "target"}

func (v value) render() string {
	if v.objects == nil || v.kind == "git-status" || v.kind == "veto" || v.kind == "rag-result" {
		// git-status objects enrich for pipelines; rendering keeps
		// the original porcelain text, never re-joined fields.
		return v.text
	}
	if v.kind == "ls-entry" {
		return renderLs(v)
	}
	var b strings.Builder
	for _, o := range v.objects {
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := []string{}
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%v", o[k]))
		}
		b.WriteString(strings.Join(parts, "\t") + "\n")
	}
	return b.String()
}

// renderLs: tabular, one line per entry, columns aligned.
// name-only entries (plain ls) render the original text verbatim.
func renderLs(v value) string {
	long := false
	for _, o := range v.objects {
		if _, ok := o["mode"]; ok {
			long = true
			break
		}
	}
	if !long {
		return v.text
	}
	rows := make([][]string, 0, len(v.objects))
	widths := make([]int, len(lsColumns))
	for _, o := range v.objects {
		row := make([]string, len(lsColumns))
		for i, col := range lsColumns {
			if val, ok := o[col]; ok {
				if col == "target" {
					row[i] = "-> " + fmt.Sprintf("%v", val)
				} else {
					row[i] = fmt.Sprintf("%v", val)
				}
			}
			if len(row[i]) > widths[i] {
				widths[i] = len(row[i])
			}
		}
		rows = append(rows, row)
	}
	var b strings.Builder
	for _, row := range rows {
		parts := []string{}
		for i, cell := range row {
			if cell == "" {
				continue
			}
			switch lsColumns[i] {
			case "links", "size": // numeric columns right-align
				parts = append(parts, fmt.Sprintf("%*s", widths[i], cell))
			case "name", "target": // trailing columns unpadded
				parts = append(parts, cell)
			default:
				parts = append(parts, fmt.Sprintf("%-*s", widths[i], cell))
			}
		}
		b.WriteString(strings.Join(parts, "  ") + "\n")
	}
	return b.String()
}

// lsLongFormat reports whether args request long listing (-l in any
// combined short flag, or --format=long / --format long).
func lsLongFormat(args []string) bool {
	for i, a := range args[1:] {
		if a == "--" {
			break
		}
		if a == "--format=long" || (a == "--format" && i+2 < len(args) && args[i+2] == "long") {
			return true
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a[1:], "l") {
			return true
		}
	}
	return false
}

// parseLsLine parses one `ls -l` line into an entry object.
// ok=false for the "total N" header and unrecognized lines.
func parseLsLine(line string) (map[string]any, bool) {
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] == "total" {
		return nil, false
	}
	mode := fields[0]
	if len(mode) < 10 || !strings.ContainsRune("-dlbcps", rune(mode[0])) {
		return nil, false
	}
	links, err := strconv.Atoi(fields[1])
	if err != nil {
		return nil, false
	}
	obj := map[string]any{
		"mode":     mode,
		"links":    links,
		"owner":    fields[2],
		"group":    fields[3],
		"modified": fields[5] + " " + fields[6] + " " + fields[7],
	}
	if size, err := strconv.Atoi(fields[4]); err == nil {
		obj["size"] = size
	} else {
		obj["size"] = fields[4] // human sizes (-lh): 4.0K
	}
	// name is the remainder after the 8 fixed fields (spaces preserved);
	// split symlink target off "name -> target".
	rest := line
	for i := 0; i < 8; i++ {
		idx := strings.Index(rest, fields[i])
		rest = strings.TrimLeft(rest[idx+len(fields[i]):], " \t")
	}
	if name, target, found := strings.Cut(rest, " -> "); found {
		obj["name"] = name
		obj["target"] = target
	} else {
		obj["name"] = rest
	}
	return obj, true
}

// enrichers: dispatch by command pattern; text fallback envelope.
func enrich(cmd *command, out string) value {
	if len(cmd.args) > 0 {
		switch {
		case filepath.Base(cmd.args[0]) == "ls":
			var objs []map[string]any
			if lsLongFormat(cmd.args) {
				for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
					if obj, ok := parseLsLine(line); ok {
						objs = append(objs, obj)
					}
				}
				if objs != nil {
					return value{objs, out, "ls-entry"}
				}
			}
			for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if line != "" {
					objs = append(objs, map[string]any{"name": line})
				}
			}
			return value{objs, out, "ls-entry"}
		case filepath.Base(cmd.args[0]) == "git" && gitSubcommand(cmd.args) == "status" && gitStatusPorcelain(cmd.args):
			var objs []map[string]any
			for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if len(line) > 3 {
					objs = append(objs, map[string]any{"status": strings.TrimSpace(line[:2]), "path": line[3:]})
				}
			}
			if objs != nil {
				return value{objs, out, "git-status"}
			}
		}
	}
	trimmed := strings.TrimSpace(out)
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			switch p := parsed.(type) {
			case []any:
				var objs []map[string]any
				for _, e := range p {
					if m, ok := e.(map[string]any); ok {
						objs = append(objs, m)
					} else {
						objs = append(objs, map[string]any{"value": e})
					}
				}
				return value{objs, out, "json"}
			case map[string]any:
				return value{[]map[string]any{p}, out, "json"}
			}
		}
	}
	return value{nil, out, "text"}
}

// ---------- recording ----------

func record(entry map[string]any) {
	// capture-record: history never stores raw commands.
	if cmd, ok := entry["cmd"].(string); ok {
		entry["cmd"] = scrubCommandString(cmd)
	}
	if evs, ok := entry["events"].([]map[string]any); ok {
		for _, e := range evs {
			if c, ok := e["command"].(string); ok {
				e["command"] = scrubCommandString(c)
			}
		}
	}
	path := os.Getenv("CASU_SHELL_LOG")
	if path == "" {
		path = filepath.Join(effectiveHome(), ".local/share/casu-shell/history.jsonl")
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(entry)
	f.Write(append(b, '\n'))
}

// ---------- executor ----------

type shell struct {
	table        *transitionTable
	doctor       string
	tx           string
	stdout       io.Writer
	stderr       io.Writer
	vars         map[string]string
	funcs        map[string]node
	positional   []string
	lastExit     int
	breakFlag    bool
	continueFlag bool
	returnFlag   bool
	surfaced     map[string]bool
	ext          *extHost
	depth        int
	interactive  bool
	login        bool
	zero         string
	traps        map[string]string
	trapMu       *sync.Mutex
	exitFlag     bool
	exitCode     int
	jobs         *jobTable
	lastBgID     int
	jobRef       *job
	pendingStdin string
	lastReadSrc  string
	// last completed command, for friction entries (friction.go)
	captureTxID       string
	captureDirtyDelta []string
	lastCapture       *captureWriter
	lastSignal        string
	lastCmd           string
	lastClass         string
	lastCmdExit       int
	orientShown       bool
	orientInject      bool // non-interactive entry: prompt into stdout
	emitStructured    bool // json-kind object output emitted (phase 6)
	session           string
	sessionOwned      bool // this process owns the session id (not inherited)
	txTouched         bool // a casu tx command ran in this session
	orientDoneSession bool // casu orient ran in this session
	launchBannerShown bool // CASU_SHELL_LAUNCH_STDOUT banner printed
	// cash phases 1-2: shared options + execution context
	opts              shellOptions
	optsInit          bool
	shopts            map[string]bool
	aliases           map[string]string
	exported          map[string]bool
	readonlyVars      map[string]bool
	hashTable         map[string]string
	exemptDepth       int // errexit/ERR-exempt context nesting
	trapDepth         int // function/subshell/stage/subst nesting for trap inheritance
	funcDepth         int
	loopDepth         int
	pipeDepth         int
	pipeStatus        []int
	inTrap            int
	sourceKind        string // c | script | stdin | interactive | eval | source | subst | rc
	inInteractiveLoop bool
	expandErr         string
	expandFatal       bool
	expandFailglob    bool
	expandFatalCode   int
	substExit         int
	cwdLogical        string
	stdin             io.Reader
	stdinBuf          *bufio.Reader
	lineno            int
	startTime         time.Time
	localStack        []map[string]*string // saved locals per function call
	breakLevels       int
	contLevels        int
	dirStack          []string
	stdinBlocked      bool
	suppressAfter     bool
}

func (sh *shell) ensureInit() {
	if sh.vars == nil {
		sh.vars = map[string]string{}
	}
	if sh.funcs == nil {
		sh.funcs = map[string]node{}
	}
	if sh.surfaced == nil {
		sh.surfaced = map[string]bool{}
	}
	if sh.traps == nil {
		sh.traps = map[string]string{}
	}
	if sh.trapMu == nil {
		sh.trapMu = &sync.Mutex{}
	}
	if sh.jobs == nil {
		sh.jobs = &jobTable{}
	}
	if sh.stdout == nil {
		sh.stdout = os.Stdout
	}
	if sh.stderr == nil {
		sh.stderr = os.Stderr
	}
	if !sh.optsInit {
		sh.opts = defaultOptions()
		sh.optsInit = true
		if _, ok := os.LookupEnv("POSIXLY_CORRECT"); ok {
			sh.opts.posix = true
		}
	}
	if sh.shopts == nil {
		sh.shopts = copyMap(shoptDefaults)
	}
	if sh.aliases == nil {
		sh.aliases = map[string]string{}
	}
	if sh.exported == nil {
		sh.exported = map[string]bool{}
	}
	if sh.readonlyVars == nil {
		sh.readonlyVars = map[string]bool{}
	}
	if sh.hashTable == nil {
		sh.hashTable = map[string]string{}
	}
	if sh.pipeStatus == nil {
		sh.pipeStatus = []int{0}
	}
	if sh.cwdLogical == "" {
		if pwd := os.Getenv("PWD"); pwd != "" && filepath.IsAbs(pwd) {
			if cwd, err := os.Getwd(); err == nil {
				if resolved, err := filepath.EvalSymlinks(pwd); err == nil && resolved == cwd {
					sh.cwdLogical = pwd
				}
			}
		}
		if sh.cwdLogical == "" {
			sh.cwdLogical, _ = os.Getwd()
		}
	}
	if sh.startTime.IsZero() {
		sh.startTime = time.Now()
	}
	if sh.sourceKind == "" {
		sh.sourceKind = "c"
	}
	sh.sessionID()
}

// setInteractive applies interactive defaults (histexpand,
// history, emacs on unless vi) once the shell knows it is
// interactive.
func (sh *shell) setInteractive() {
	sh.ensureInit()
	if sh.interactive {
		return
	}
	sh.interactive = true
	sh.opts.histexpand = true
	sh.opts.history = true
	if !sh.opts.vi {
		sh.opts.emacs = true
	}
	sh.shopts["expand_aliases"] = true
}

func (sh *shell) runLine(line string) int {
	if code, handled := sh.runLineOrientInject(line); handled {
		return code
	}
	return sh.runLineInner(line)
}

// runLineInner executes a program chunk by chunk: a chunk is one
// complete command (possibly multi-line: if/for/while/case,
// heredoc, quotes, trailing operators). chunking is what makes
// alias definitions, extglob toggles, verbose, onecmd, and
// set -v take effect on the next command the way bash's
// read-parse-execute loop does, and keeps the gate at invocation:
// orient/classification surface once, never mid-script prompts.
func (sh *shell) runLineInner(line string) int {
	if strings.TrimSpace(line) == "" {
		return sh.lastExit
	}
	if strings.Contains(line, "tx open") || strings.Contains(line, "tx progress") ||
		strings.Contains(line, "tx do") || strings.Contains(line, "tx turn") {
		sh.txTouched = true
	}
	sh.ensureInit()
	sh.refreshState()
	sh.depth++
	code := sh.runProgram(line, sh.sourceKind)
	sh.depth--
	if sh.exitFlag {
		code = sh.exitCode
	}
	sh.lastExit = code
	return code
}

// runProgram executes src as complete-command chunks under the
// given source kind (c/script/stdin/...), honoring noexec,
// verbose, and onecmd.
func (sh *shell) runProgram(src, kind string) int {
	sh.ensureInit()
	savedKind := sh.sourceKind
	sh.sourceKind = kind
	defer func() { sh.sourceKind = savedKind }()
	exit := sh.lastExit
	for _, chunk := range splitChunks(src, sh) {
		if strings.TrimSpace(chunk) == "" {
			continue
		}
		sh.lineno++
		sh.notifyJobs()
		if sh.opts.verbose {
			// print input lines as read, to stderr
			fmt.Fprint(sh.stderr, chunk)
			if !strings.HasSuffix(chunk, "\n") {
				fmt.Fprintln(sh.stderr)
			}
		}
		prog, err := parseProgramOpts(chunk, sh)
		if err != nil {
			fmt.Fprintln(sh.stderr, "cash:", err)
			sh.lastExit = 2
			return 2
		}
		if sh.opts.noexec && !sh.inInteractiveLoop {
			continue // parse only; syntax errors above still report
		}
		_, exit = sh.execAndAfter(prog, value{nil, "", "text"})
		sh.lastExit = exit
		if sh.exitFlag {
			return sh.exitCode
		}
		if sh.returnFlag {
			break
		}
		if sh.opts.onecmd && (kind == "script" || kind == "stdin") {
			break
		}
	}
	return exit
}

// splitChunks splits a program into complete commands using the
// same completeness check as the interactive continuation prompt.
func splitChunks(src string, sh *shell) []string {
	lines := strings.SplitAfter(src, "\n")
	var chunks []string
	var cur strings.Builder
	for _, line := range lines {
		cur.WriteString(line)
		if !needsInputOpts(cur.String(), sh) {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}
	return chunks
}

// notifyJobs prints job-completion notices when monitor or
// notify is on (bash -b/-m), before the next command.
func (sh *shell) notifyJobs() {
	if !sh.opts.monitor && !sh.opts.notify {
		return
	}
	sh.ensureInit()
	for _, j := range sh.jobs.all() {
		if j.getState() == "Done" && !j.notified {
			j.notified = true
			fmt.Fprintf(sh.stderr, "[%d]+ Done %s\n", j.id, j.cmd)
		}
	}
}

// rawAssignment reports whether a raw word is a syntactically
// valid assignment name=value (before expansion; quoted
// "FOO=bar" is not an assignment).
func rawAssignment(raw string) (string, string, bool) {
	k, v, ok := strings.Cut(raw, "=")
	if !ok || !validName(k) {
		return "", "", false
	}
	return k, v, true
}

func (sh *shell) runSimple(sn *simpleNode, in value) (value, int) {
	sh.ensureInit()
	sh.expandErr, sh.expandFatal, sh.expandFailglob, sh.expandFatalCode = "", false, false, 0
	sh.substExit = 0
	// assignment words: leading ones always; with keyword (-k),
	// assignment words anywhere in the command
	var assignments []struct{ k, v string }
	var restRaw []string
	seenCommand := false
	for _, w := range sn.words {
		if k, vRaw, ok := rawAssignment(w); ok && (!seenCommand || sh.opts.keyword) {
			assignments = append(assignments, struct{ k, v string }{k, sh.expandAssignValue(vRaw)})
			continue
		}
		seenCommand = true
		restRaw = append(restRaw, w)
	}
	// expand command words; assignment-like args to declare-family
	// builtins expand without splitting/glob, as bash
	var args []string
	declareFamily := false
	if len(restRaw) > 0 {
		switch restRaw[0] {
		case "declare", "typeset", "local", "export", "readonly":
			declareFamily = true
		}
	}
	for idx, w := range restRaw {
		if declareFamily && idx > 0 {
			if k, vRaw, ok := rawAssignment(w); ok {
				args = append(args, k+"="+sh.expandAssignValue(vRaw))
				continue
			}
		}
		args = append(args, sh.expandWord(w)...)
	}
	redir := map[string]string{}
	for k, v := range sn.redir {
		expanded := sh.expandWord(v)
		if len(expanded) > 1 {
			fmt.Fprintf(sh.stderr, "cash: %s: ambiguous redirect\n", v)
			return value{nil, "", "text"}, 1
		}
		if len(expanded) == 1 {
			redir[k] = expanded[0]
		}
	}
	if sh.expandErr != "" {
		return value{nil, "", "text"}, sh.expansionFailure()
	}
	cmd := &command{env: map[string]string{}, args: args, redirect: redir,
		mergeErr: sn.merge, clobber: sn.clobber, stdoutToErr: sn.stdoutToErr}
	for _, a := range assignments {
		cmd.env[a.k] = a.v
	}
	if sn.heredoc != nil {
		cmd.heredoc = sh.heredocText(sn.heredoc)
		cmd.hasHeredoc = true
		if in.objects == nil && in.text == "" {
			in = value{nil, cmd.heredoc, "text"}
		}
	}
	if sn.hasHerestr {
		cmd.heredoc = sh.expandWordNoSplit(sn.herestring) + "\n"
		cmd.hasHeredoc = true
		if in.objects == nil && in.text == "" {
			in = value{nil, cmd.heredoc, "text"}
		}
		if sh.expandErr != "" {
			return value{nil, "", "text"}, sh.expansionFailure()
		}
	}
	if sh.expandErr != "" {
		return value{nil, "", "text"}, sh.expansionFailure()
	}
	// assignment-only command: assignments persist, status is
	// the last command substitution's status (bash)
	if len(cmd.args) == 0 {
		if code, ok := sh.prepareRedirects(cmd); !ok {
			return value{nil, "", "text"}, code
		}
		for _, a := range assignments {
			if sh.readonlyVars[a.k] {
				// readonly assignment exits a non-interactive
				// shell (bash), code 1
				sh.expandError(fmt.Sprintf("%s: readonly variable", a.k), true)
				sh.expandFatalCode = 1
				return value{nil, "", "text"}, sh.expansionFailure()
			}
			sh.setVar(a.k, a.v)
		}
		if sh.expandErr != "" {
			return value{nil, "", "text"}, sh.expansionFailure()
		}
		sh.debugTrap()
		sh.xtracePrint(assignments, nil)
		code := sh.substExit
		sh.lastExit = code
		if sh.pipeDepth == 0 {
			sh.pipeStatus = []int{code}
		}
		sh.emit(cmd, value{nil, "", "text"})
		return value{nil, "", "text"}, code
	}
	class := classify(cmd)
	start := time.Now()
	sh.fireHook("exec.pre", class, strings.Join(cmd.args, " "), 0)
	if sh.table != nil {
		if cls, ok := sh.table.Classes[class]; ok && cls.StateChanging {
			sh.surfaceConventions(class)
		}
		// exec.pre veto: deny prevents execution, reason envelope
		// on stdout (veto.go), exit 126, recorded.
		if v := evaluateVeto(sh.table, class, cmd.args, sh.doctor, sh.tx, sh.orientReceipt()); v != nil {
			out, code := sh.denyCommand(v, args, class, start)
			fmt.Fprint(sh.stdout, out.text)
			return out, code
		}
	}
	// redirect pre-checks after the veto (a denied command must
	// not touch its redirect target), before execution (bash
	// truncates > before running, noclobber refuses)
	if code, ok := sh.prepareRedirects(cmd); !ok {
		return value{nil, "", "text"}, code
	}
	sh.debugTrap()
	sh.xtracePrint(assignments, cmd.args)
	// prefix assignments: visible to the command (function,
	// builtin, external), restored after — except posix special
	// builtins, where they persist
	restore := sh.applyPrefixAssignments(assignments, cmd)
	sh.lastCapture, sh.lastSignal = nil, ""
	sh.captureDirtyDelta = nil
	var dirtyBefore map[string]bool
	if classifyGloss(cmd.args, cmd.redirect).Enforcement != "free" {
		dirtyBefore = dirtySnapshot()
	}
	doneHeartbeat := make(chan struct{})
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-doneHeartbeat:
				return
			case <-t.C:
				if sh.lastCapture != nil {
					rec := sh.lastCapture.running()
					rec["kind"] = "capture-running"
					rec["cmd"] = strings.Join(cmd.args, " ")
					rec["session"] = sh.sessionID()
					record(rec)
				}
			}
		}
	}()
	out, code := sh.execCmdRedirected(cmd, in)
	if dirtyBefore != nil {
		sh.captureDirtyDelta = dirtyDelta(dirtyBefore, dirtySnapshot())
	}
	close(doneHeartbeat)
	restore()
	sh.fireHookArgs("exec.post", class, strings.Join(cmd.args, " "), code, cmd.args, cmd.redirect)
	if code == 0 && isOrientRun(cmd.args) {
		sh.markOrientRun()
	}
	sum := sha256.Sum256([]byte(out.render()))
	cwd, _ := os.Getwd()
	doc := ""
	if sh.table != nil {
		doc = sh.table.Classes[class].Doc
	}
	g := classifyGloss(cmd.args, cmd.redirect)
	hist := map[string]any{"ts": start.Format(time.RFC3339), "cmd": strings.Join(cmd.args, " "), "class": class, "glossTier": g.Tier, "glossClass": g.Class, "gloss": g.Gloss, "verdict": "valid", "doc": doc, "cwd": cwd, "exit": code, "ms": time.Since(start).Milliseconds(), "kind": out.kind, "sha256": hex.EncodeToString(sum[:]), "doctor": sh.doctor, "tx": sh.tx, "session": sh.sessionID()}
	if sh.lastCapture != nil {
		for k, v := range sh.lastCapture.fields(code, sh.lastSignal) {
			hist[k] = v
		}
	}
	record(hist)
	sh.forwardCapture(cmd, g, code, sh.lastSignal, time.Since(start))
	sh.lastExit = code
	if sh.pipeDepth == 0 {
		sh.pipeStatus = []int{code}
	}
	if len(cmd.args) > 0 && cmd.args[0] != "friction" {
		sh.lastCmd, sh.lastClass, sh.lastCmdExit = strings.Join(cmd.args, " "), class, code
	}
	sh.emit(cmd, out)
	return out, code
}

// expandAssignValue expands an assignment value: tilde after
// leading ~ and after :, no splitting, no glob.
func (sh *shell) expandAssignValue(vRaw string) string {
	parts := strings.Split(vRaw, ":")
	for i, p := range parts {
		if strings.HasPrefix(p, "~") && (i == 0 || true) {
			parts[i] = sh.expandWordNoSplit(p)
		} else {
			parts[i] = sh.expandWordNoSplit(p)
		}
	}
	return strings.Join(parts, ":")
}

// prepareRedirects validates and pre-truncates redirects.
// returns (code, false) when the command must not run.
func (sh *shell) prepareRedirects(cmd *command) (int, bool) {
	if target, ok := cmd.redirect["<"]; ok && !cmd.hasHeredoc {
		if _, err := os.Stat(target); err != nil {
			fmt.Fprintf(sh.stderr, "cash: %s: No such file or directory\n", target)
			return 1, false
		}
	}
	if target, ok := cmd.redirect[">"]; ok {
		if sh.opts.noclobber && !cmd.clobber {
			if info, err := os.Stat(target); err == nil &&
				info.Mode()&os.ModeCharDevice == 0 {
				fmt.Fprintf(sh.stderr, "cash: %s: cannot overwrite existing file\n", target)
				return 1, false
			}
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(sh.stderr, "cash: %s: %s\n", target, errText(err))
			return 1, false
		}
		f.Close()
	}
	if target, ok := cmd.redirect[">>"]; ok {
		f, err := os.OpenFile(target, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(sh.stderr, "cash: %s: %s\n", target, errText(err))
			return 1, false
		}
		f.Close()
	}
	for _, key := range []string{"2>", "2>>"} {
		if target, ok := cmd.redirect[key]; ok {
			flag := os.O_CREATE | os.O_TRUNC | os.O_WRONLY
			if key == "2>>" {
				flag = os.O_CREATE | os.O_APPEND | os.O_WRONLY
			}
			f, err := os.OpenFile(target, flag, 0o644)
			if err != nil {
				fmt.Fprintf(sh.stderr, "cash: %s: %s\n", target, errText(err))
				return 1, false
			}
			f.Close()
		}
	}
	return 0, true
}

func errText(err error) string {
	if os.IsNotExist(err) {
		return "No such file or directory"
	}
	if os.IsPermission(err) {
		return "Permission denied"
	}
	return err.Error()
}

func (sh *shell) xtracePrint(assignments []struct{ k, v string }, args []string) {
	if !sh.opts.xtrace {
		return
	}
	ps4 := os.Getenv("PS4")
	if ps4 == "" {
		if v, ok := sh.vars["PS4"]; ok {
			ps4 = v
		}
	}
	if ps4 == "" {
		ps4 = "+ "
	} else {
		// expand $LINENO etc in PS4
		var b strings.Builder
		for i := 0; i < len(ps4); i++ {
			if ps4[i] == '$' {
				v, n := sh.expandDollar(ps4[i:])
				b.WriteString(v)
				i += n - 1
			} else {
				b.WriteByte(ps4[i])
			}
		}
		ps4 = b.String()
	}
	// bash replicates PS4's first character per nesting depth
	if sh.funcDepth > 0 && len(ps4) > 0 {
		ps4 = strings.Repeat(ps4[:1], sh.funcDepth) + ps4
	}
	var parts []string
	for _, a := range assignments {
		parts = append(parts, a.k+"="+shellQuote(a.v))
	}
	parts = append(parts, args...)
	fmt.Fprintln(sh.stderr, ps4+strings.Join(parts, " "))
}

var specialBuiltins = map[string]bool{
	".": true, ":": true, "break": true, "continue": true,
	"eval": true, "exec": true, "exit": true, "export": true,
	"readonly": true, "return": true, "set": true, "shift": true,
	"trap": true, "unset": true,
}

// applyPrefixAssignments sets prefix assignment vars for the
// duration of the command and returns the restore func.
func (sh *shell) applyPrefixAssignments(assignments []struct{ k, v string }, cmd *command) func() {
	if len(assignments) == 0 {
		return func() {}
	}
	if sh.opts.posix && len(cmd.args) > 0 && specialBuiltins[cmd.args[0]] {
		for _, a := range assignments {
			sh.setVar(a.k, a.v)
		}
		return func() {}
	}
	type saved struct {
		k        string
		val      string
		hadVar   bool
		envVal   string
		hadEnv   bool
		exported bool
	}
	var saves []saved
	for _, a := range assignments {
		old, hadVar := sh.vars[a.k]
		envVal, hadEnv := os.LookupEnv(a.k)
		saves = append(saves, saved{a.k, old, hadVar, envVal, hadEnv, sh.exported[a.k]})
		sh.vars[a.k] = a.v
		sh.exported[a.k] = true
		os.Setenv(a.k, a.v)
	}
	return func() {
		for _, s := range saves {
			if s.hadVar {
				sh.vars[s.k] = s.val
			} else {
				delete(sh.vars, s.k)
			}
			if s.hadEnv {
				os.Setenv(s.k, s.envVal)
			} else {
				os.Unsetenv(s.k)
			}
			if s.exported {
				sh.exported[s.k] = true
			} else {
				delete(sh.exported, s.k)
			}
		}
	}
}

// execCmdRedirected runs execCmd with 2>/2>> and >&2 applied to
// the shell's stderr/stdout for builtins; external commands get
// the same through their own wiring in execCmd.
// execCmdRedirected runs execCmd with 2>/2>> and >&2 applied to
// the shell's stderr/stdout for builtins; external commands get
// the same through their own wiring in execCmd.
func (sh *shell) execCmdRedirected(cmd *command, in value) (value, int) {
	if target, ok := cmd.redirect["<"]; ok && !cmd.hasHeredoc {
		if b, err := os.ReadFile(target); err == nil {
			savedPending, savedSrc := sh.pendingStdin, sh.lastReadSrc
			sh.pendingStdin, sh.lastReadSrc = string(b), string(b)
			defer func() { sh.pendingStdin, sh.lastReadSrc = savedPending, savedSrc }()
			if in.objects == nil && in.text == "" {
				in = value{nil, string(b), "text"}
			}
		}
	}
	var errFile *os.File
	if target, ok := cmd.redirect["2>"]; ok {
		errFile, _ = os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	} else if target, ok := cmd.redirect["2>>"]; ok {
		errFile, _ = os.OpenFile(target, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	}
	if errFile != nil {
		saved := sh.stderr
		sh.stderr = errFile
		out, code := sh.execCmd(cmd, in)
		sh.stderr = saved
		errFile.Close()
		return out, code
	}
	return sh.execCmd(cmd, in)
}

func (sh *shell) emit(cmd *command, out value) {
	if out.kind == "json" && out.objects != nil {
		// structured-object output: orient prompt defers (phase 6)
		sh.emitStructured = true
	}
	text := out.render()
	if target, ok := cmd.redirect[">"]; ok {
		os.WriteFile(target, []byte(text), 0o644)
		return
	}
	if target, ok := cmd.redirect[">>"]; ok {
		f, _ := os.OpenFile(target, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if f != nil {
			f.WriteString(text)
			f.Close()
		}
		return
	}
	if cmd.stdoutToErr {
		fmt.Fprint(sh.stderr, text)
		return
	}
	if cmd.mergeErr {
		// 2>&1 with no file redirect: stderr already merged for
		// external commands; builtin output stays on stdout
		fmt.Fprint(sh.stdout, text)
		return
	}
	fmt.Fprint(sh.stdout, text)
}

func isBuiltin(name string) bool {
	switch name {
	case "cd", "export", "pwd", "echo", "printf", "break", "continue",
		"return", "shift", "local", "declare", "typeset", "set",
		"shopt", "test", "[", "true", "false", ":", "count",
		"json", "where", "trap", "jobs", "fg", "bg", "wait", "kill",
		"exit", "exec", "command", "type", "alias", "unalias",
		"umask", "hash", "readonly", "unset", "read", "eval", ".",
		"source", "friction", "rag", "help", "dirs", "pushd", "popd",
		"history", "fc", "getopts", "let", "enable", "builtin",
		"caller", "times", "ulimit", "compgen", "complete", "compopt",
		"bind", "suspend", "disown", "logout":
		return true
	}
	return false
}

// read [-r] [-p prompt] [-a array] [var...]: one line from
// heredoc/pipeline/redirect stdin, else the shell's stdin.
func (sh *shell) readBuiltin(args []string, in value) (value, int) {
	var vars []string
	raw := false
	arrayVar := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(vars) == 0 && strings.HasPrefix(a, "-") && a != "-" {
			for j := 1; j < len(a); j++ {
				switch a[j] {
				case 'r':
					raw = true
				case 'p':
					if j+1 < len(a) {
						j = len(a)
					} else if i+1 < len(args) {
						i++
						fmt.Fprint(sh.stderr, args[i])
					}
				case 'a':
					if i+1 < len(args) {
						i++
						arrayVar = args[i]
					}
					j = len(a)
				case 't', 'n', 'N', 'u', 'd':
					if i+1 < len(args) {
						i++
					}
					j = len(a)
				}
			}
			continue
		}
		vars = append(vars, a)
	}
	if len(vars) == 0 && arrayVar == "" {
		vars = []string{"REPLY"}
	}
	src := sh.pendingStdin
	if src == "" && in.text != "" && in.text != sh.lastReadSrc {
		src = in.text
		sh.lastReadSrc = in.text
	}
	var line string
	if src != "" {
		var rest string
		line, rest, _ = strings.Cut(src, "\n")
		sh.pendingStdin = rest
		if rest == "" && !strings.HasSuffix(src, "\n") && line == "" {
			return value{nil, "", "text"}, 1
		}
	} else {
		// shell stdin (script/-c reading data, interactive)
		if sh.stdin == nil {
			sh.lastReadSrc = ""
			return value{nil, "", "text"}, 1
		}
		if sh.stdinBuf == nil {
			sh.stdinBuf = bufio.NewReader(sh.stdin)
		}
		l, err := sh.stdinBuf.ReadString('\n')
		if l == "" && err != nil {
			return value{nil, "", "text"}, 1
		}
		line = strings.TrimSuffix(strings.TrimSuffix(l, "\n"), "\r")
		if err != nil && line == "" {
			return value{nil, "", "text"}, 1
		}
	}
	if !raw {
		// backslash escapes next char; trailing backslash joins
		var b strings.Builder
		for i := 0; i < len(line); i++ {
			if line[i] == '\\' && i+1 < len(line) {
				i++
			}
			b.WriteByte(line[i])
		}
		line = b.String()
	}
	ifs := sh.varGetRaw("IFS")
	fields := splitIFS(line, ifs)
	if arrayVar != "" {
		// no array type in cash vars; store space-joined and
		// name[0..] pseudo-vars for ${name[n]}-less access
		sh.setVar(arrayVar, strings.Join(fields, " "))
		for i, f := range fields {
			sh.vars[fmt.Sprintf("%s[%d]", arrayVar, i)] = f
		}
		return value{nil, "", "text"}, 0
	}
	for i, v := range vars {
		if i == len(vars)-1 && len(fields) > i {
			// last var gets the remainder, IFS-trimmed at edges
			sh.setVar(v, strings.Join(fields[i:], " "))
		} else if i < len(fields) {
			sh.setVar(v, fields[i])
		} else {
			sh.setVar(v, "")
		}
	}
	return value{nil, "", "text"}, 0
}

func splitIFS(s, ifs string) []string {
	if ifs == "" {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	var fields []string
	i := 0
	for i < len(s) {
		for i < len(s) && strings.IndexByte(ifs, s[i]) >= 0 &&
			(s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && strings.IndexByte(ifs, s[i]) < 0 {
			i++
		}
		fields = append(fields, s[start:i])
		if i < len(s) && !(s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
			i++ // non-whitespace delimiter
		}
	}
	return fields
}

func (sh *shell) execCmd(cmd *command, in value) (value, int) {
	return sh.execCmdMode(cmd, in, true)
}

// execCmdNoFunc: command builtin path, functions bypassed.
func (sh *shell) execCmdNoFunc(cmd *command, in value) (value, int) {
	return sh.execCmdMode(cmd, in, false)
}

func (sh *shell) execCmdMode(cmd *command, in value, allowFunc bool) (value, int) {
	sh.ensureInit()
	if len(cmd.args) == 0 {
		return value{nil, "", "text"}, 0
	}
	if allowFunc {
		if body, ok := sh.funcs[cmd.args[0]]; ok {
			return sh.callFunction(cmd.args[0], body, cmd, in)
		}
	}
	if out, code, ok := sh.extBuiltin(cmd, in); ok {
		return out, code
	}
	if out, code, ok := sh.builtinCmd(cmd, in); ok {
		if sh.expandErr != "" {
			if ecode := sh.expansionFailure(); code == 0 {
				code = ecode
			}
		}
		return out, code
	}
	// autocd: bare directory name cds (interactive only, bash)
	if sh.interactive && sh.shoptOn("autocd") && len(cmd.args) == 1 {
		if info, err := os.Stat(cmd.args[0]); err == nil && info.IsDir() {
			return sh.cdBuiltin(cmd.args)
		}
	}
	return sh.execExternal(cmd, in)
}

func (sh *shell) callFunction(name string, body node, cmd *command, in value) (value, int) {
	savedPositional := sh.positional
	sh.positional = cmd.args[1:]
	sh.funcDepth++
	sh.trapDepth++
	sh.localStack = append(sh.localStack, map[string]*string{})
	out, code := sh.execAndAfter(body, in)
	// restore locals
	frame := sh.localStack[len(sh.localStack)-1]
	sh.localStack = sh.localStack[:len(sh.localStack)-1]
	for k, old := range frame {
		if old == nil {
			delete(sh.vars, k)
		} else {
			sh.vars[k] = *old
		}
	}
	sh.trapDepth--
	sh.funcDepth--
	sh.positional = savedPositional
	if sh.returnFlag {
		sh.returnFlag = false
	}
	if out.objects == nil {
		out.text = "" // already emitted by inner commands
	}
	sh.returnTrap(code, false)
	sh.lastExit = code
	return out, code
}

func (sh *shell) execExternal(cmd *command, in value) (value, int) {
	c := exec.Command(cmd.args[0], cmd.args[1:]...)
	// environment: inherited + exported shell vars + prefix
	// assignments + cash session/option reflection
	envMap := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		envMap[k] = v
	}
	for k := range sh.exported {
		if v, ok := sh.vars[k]; ok {
			envMap[k] = v
		}
	}
	envMap["CASU_SHELL"] = "1"
	envMap["CASU_SHELL_SESSION_ID"] = sh.sessionID()
	envMap["SHELLOPTS"] = sh.shellOptsVar()
	envMap["BASHOPTS"] = sh.bashOptsVar()
	envMap["PWD"] = sh.cwdLogical
	for k, v := range cmd.env {
		envMap[k] = v
	}
	env := make([]string, 0, len(envMap))
	for k, v := range envMap {
		env = append(env, k+"="+v)
	}
	c.Env = env
	if cmd.hasHeredoc {
		c.Stdin = strings.NewReader(cmd.heredoc)
	} else if target, ok := cmd.redirect["<"]; ok {
		if b, err := os.ReadFile(target); err == nil {
			c.Stdin = bytes.NewReader(b)
		}
	} else if in.text != "" || in.objects != nil {
		c.Stdin = strings.NewReader(in.render())
	} else if sh.stdin != nil && !sh.stdinBlocked {
		// external commands inherit the shell's stdin when it
		// is not the program source (script/-c data pipes)
		if sh.stdinBuf != nil {
			c.Stdin = sh.stdinBuf
		} else {
			c.Stdin = sh.stdin
		}
	}
	retain := os.Getenv("CASU_CAPTURE_RETAIN") == "1"
	stdout := newCaptureWriter(retain)
	stderr := newCaptureWriter(retain)
	sh.lastCapture = stdout
	c.Stdout = stdout
	if cmd.mergeErr {
		c.Stderr = stdout
	} else if target, ok := cmd.redirect["2>"]; ok {
		f, _ := os.Create(target)
		if f != nil {
			defer f.Close()
			c.Stderr = f
		}
	} else if target, ok := cmd.redirect["2>>"]; ok {
		f, _ := os.OpenFile(target, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if f != nil {
			defer f.Close()
			c.Stderr = f
		}
	} else {
		c.Stderr = stderr
	}
	err := c.Start()
	if err == nil {
		if sh.jobRef != nil {
			sh.jobRef.setProc(c.Process)
		}
		if sh.opts.hashall {
			if path, lerr := exec.LookPath(cmd.args[0]); lerr == nil {
				sh.hashTable[cmd.args[0]] = path
			}
		}
		err = c.Wait()
	}
	if len(stderr.value) > 0 {
		fmt.Fprint(sh.stderr, string(stderr.value))
	}
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
			if code < 0 {
				if ws, ok := ee.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					sh.lastSignal = ws.Signal().String()
					code = 128 + int(ws.Signal())
				} else {
					code = 1
				}
			}
		} else if errors.Is(err, exec.ErrNotFound) || os.IsNotExist(err) {
			fmt.Fprintf(sh.stderr, "cash: %s: command not found\n", cmd.args[0])
			code = 127
		} else if os.IsPermission(err) {
			fmt.Fprintf(sh.stderr, "cash: %s: Permission denied\n", cmd.args[0])
			code = 126
		} else {
			fmt.Fprintf(sh.stderr, "cash: %s: %v\n", cmd.args[0], err)
			code = 127
		}
	}
	if !sh.opts.posix {
		if v, ok := sh.extEnrich(cmd, string(stdout.value)); ok {
			return v, code
		}
		return enrich(cmd, string(stdout.value)), code
	}
	// posix mode: no structured-object enrichment surprises
	return value{nil, string(stdout.value), "text"}, code
}

// doctorCheck verifies cash binary + casu-shell symlink (same
// binary, both names indefinitely), shells/passwd (login = cash,
// /bin/bash kept for one-chsh rollback), and -c cleanliness.
func doctorCheck() int {
	exe, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	// canonical name is cash beside the resolved binary, whichever
	// name (cash/casu-shell/shim) invoked --doctor
	cashPath := filepath.Join(filepath.Dir(exe), "cash")
	aliasPath := filepath.Join(filepath.Dir(exe), "casu-shell")
	user := os.Getenv("CASU_SHELL_USER")
	if user == "" {
		user = "root"
	}
	fail := 0
	check := func(name string, ok bool, detail string) {
		status := "ok"
		if !ok {
			status = "FAIL"
			fail++
		}
		fmt.Printf("%s %s %s\n", status, name, detail)
	}
	info, err := os.Stat(cashPath)
	check("binary", err == nil && info.Mode()&0o111 != 0, cashPath)
	aliasInfo, aliasErr := os.Stat(aliasPath)
	check("casu-shell-symlink", aliasErr == nil && err == nil &&
		os.SameFile(info, aliasInfo), aliasPath+" -> "+cashPath+" (same binary)")
	shells, _ := os.ReadFile("/etc/shells")
	inShells := false
	aliasInShells := false
	bashInShells := false
	for _, line := range strings.Split(string(shells), "\n") {
		if strings.TrimSpace(line) == cashPath {
			inShells = true
		}
		if strings.TrimSpace(line) == aliasPath {
			aliasInShells = true
		}
		if strings.TrimSpace(line) == "/bin/bash" {
			bashInShells = true
		}
	}
	check("shells-entry", inShells, cashPath+" in /etc/shells")
	check("shells-entry-casu-shell", aliasInShells, aliasPath+" in /etc/shells")
	_, bashErr := os.Stat("/bin/bash")
	check("rollback-shell", bashErr == nil && bashInShells, "/bin/bash present and in /etc/shells")
	passwd, _ := os.ReadFile("/etc/passwd")
	loginShell := ""
	for _, line := range strings.Split(string(passwd), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 7 && fields[0] == user {
			loginShell = fields[6]
		}
	}
	check("passwd-login-shell", loginShell == cashPath, user+" shell="+loginShell)
	ver, verErr := exec.Command(cashPath, "--version").Output()
	check("version-cash", verErr == nil && strings.HasPrefix(string(ver), "cash"),
		fmt.Sprintf("--version=%q", strings.TrimSpace(string(ver))))
	// rc alias (phase 4): install creates it if absent
	rcPath := filepath.Join(effectiveHome(), ".casu-shellrc")
	if v := os.Getenv("CASU_SHELL_RC"); v != "" {
		rcPath = v
	}
	rcBytes, rcErr := os.ReadFile(rcPath)
	check("alias-bash-cash", rcErr == nil &&
		strings.Contains(string(rcBytes), "\nalias bash=cash\n") ||
		strings.HasPrefix(string(rcBytes), "alias bash=cash\n"),
		rcPath+" contains alias bash=cash")
	check("migrated-env", rcErr == nil &&
		strings.Contains(string(rcBytes), "# >>> casu-shell migrated env"),
		rcPath+" contains migrated env block (phase 5)")
	// rc redirect (phase 5): every shell rc/profile in home is
	// guard + exec cash, marker-delimited, flag per kind
	rcHome := effectiveHome()
	if v := os.Getenv("CASU_SHELL_HOME"); v != "" {
		rcHome = v
	}
	for _, rc := range []struct{ name, flag string }{
		{".bashrc", "-i"}, {".bash_profile", "-l"}, {".profile", "-l"},
		{".zshrc", "-i"}, {".zprofile", "-l"},
	} {
		path := filepath.Join(rcHome, rc.name)
		b, err := os.ReadFile(path)
		s := string(b)
		check("rc-redirect-"+rc.name, err == nil &&
			strings.Contains(s, "# >>> casu-shell rc redirect") &&
			strings.Contains(s, "# <<< casu-shell rc redirect") &&
			strings.Contains(s, `exec "$HOME/.local/bin/cash" `+rc.flag),
			path+" guard + exec cash "+rc.flag)
	}
	backupDir := filepath.Join(rcHome, ".config/casu-shell/rc-backup")
	entries, backupErr := os.ReadDir(backupDir)
	check("rc-backup", backupErr == nil && len(entries) > 0,
		backupDir+" holds pre-redirect rc copies/absent list")
	// smoke: -c stdout must be exactly the command output
	out, err := exec.Command(cashPath, "-c", "echo casu-shell-ok").Output()
	check("smoke-c", err == nil && string(out) == "casu-shell-ok\n", fmt.Sprintf("stdout=%q", string(out)))
	// smoke-pipeline (phase 6): fresh session, no orient receipt,
	// pipeline stdout still exactly the data; prompt defers
	smokeDir, _ := os.MkdirTemp("", "cash-doctor-")
	defer os.RemoveAll(smokeDir)
	smokeEnv := append(os.Environ(),
		"CASU_SHELL_ORIENT=",
		fmt.Sprintf("CASU_SHELL_SESSION_ID=doctor-smoke-%d", os.Getpid()),
		"CASU_SHELL_ORIENT_SESSION_DIR="+smokeDir)
	pipeCmd := exec.Command(cashPath, "-c", "echo a; echo b | count")
	pipeCmd.Env = smokeEnv
	out, err = pipeCmd.Output()
	check("smoke-pipeline", err == nil && string(out) == "a\n1\n",
		fmt.Sprintf("stdout=%q", string(out)))
	if fail > 0 {
		return 1
	}
	return 0
}

func main() {
	os.Exit(runShellMain(os.Args, os.Stdin, os.Stdout, os.Stderr))
}

// runShellMain is the whole invocation surface, testable
// in-process: argv0 dispatch (shims, login dash, sh posix mode),
// bash argument parity parsing, rc/profile sourcing, then
// -c/script/stdin/interactive execution. gate at invocation,
// never mid-script: classification/orient happen at entry, the
// script then runs clean.
func runShellMain(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	argv0 := "casu-shell"
	if len(argv) > 0 {
		argv0 = argv[0]
	}
	base := filepath.Base(argv0)
	if shimNames[base] {
		return runShim(base, argv[1:])
	}
	if len(argv) > 2 && argv[1] == "shim" && shimNames[argv[2]] {
		return runShim(argv[2], argv[3:])
	}
	if len(argv) > 2 && argv[1] == "surface" {
		surfaceOnce(argv[2])
		return 0
	}
	table, err := loadTable()
	if err != nil {
		fmt.Fprintln(stderr, "cash: transition table:", err)
		return 2
	}
	st := fetchState()
	sh := &shell{table: table, doctor: st.Doctor, tx: st.Tx, stdout: stdout, stderr: stderr,
		vars: map[string]string{}, funcs: map[string]node{}, surfaced: map[string]bool{},
		stdin: stdin}
	sh.ensureInit()
	// session ownership: inherited id (agent harness / parent
	// shell) outlives this process, so exit must not fire
	// session-end. a generated id means this process IS the
	// session; its exit ends it (spec owner-binding).
	sh.sessionOwned = os.Getenv("CASU_SHELL_SESSION_ID") == "" &&
		os.Getenv("JARVIS_SESSION_ID") == ""
	// argv[0] forms: -cash/-casu-shell/-bash login; sh = posix
	// mode (spec'd, no sh symlink installed); cash/casu-shell/bash
	// are shell mode
	login := strings.HasPrefix(base, "-")
	name := strings.TrimPrefix(base, "-")
	sh.zero = name
	if name == "sh" {
		sh.opts.posix = true
	}
	sh.login = login
	// inherited SHELLOPTS/BASHOPTS apply before invocation flags
	sh.importShellOpts()
	os.Setenv("CASU_SHELL_SESSION_ID", sh.sessionID())
	os.Setenv("CASU_SHELL", "1")
	if home := effectiveHome(); home != "" {
		localBin := filepath.Join(home, ".local/bin")
		if !strings.Contains(":"+os.Getenv("PATH")+":", ":"+localBin+":") {
			os.Setenv("PATH", localBin+":"+os.Getenv("PATH"))
		}
	}
	inv, err := parseInvocation(sh, argv[1:], login)
	if err != nil {
		fmt.Fprintln(stderr, err)
		fmt.Fprintln(stderr, "usage: cash [option] ... [-c command [name args...] | script [args...] | -s [args...]]")
		fmt.Fprintln(stderr, "cash --help for the full parity surface")
		return 2
	}
	switch inv.mode {
	case "help":
		fmt.Fprint(stdout, usageText())
		return 0
	case "version":
		fmt.Fprintln(stdout, versionText)
		return 0
	case "doctor":
		return doctorCheck()
	}
	sh.login = inv.login
	if inv.interactive {
		sh.setInteractive()
	}
	// stdin on a tty with no script/-c is interactive
	if inv.mode == "stdin" && !inv.stdinFlag {
		if f, ok := stdin.(*os.File); ok && isTTY(f) {
			sh.setInteractive()
		}
	}
	if sh.interactive {
		sh.shopts["expand_aliases"] = true
	}
	// function import from the environment, unless privileged
	if !sh.opts.privileged {
		sh.importFunctions()
	}
	// dump-strings: print $"..." literals, never execute, no rc
	if inv.dump != "" {
		src, sourceName, code := dumpSource(inv, stdin, stderr)
		if code >= 0 {
			return code
		}
		fmt.Fprint(stdout, dumpStrings(src, inv.dump, sourceName))
		return 0
	}
	sh.positional = inv.positional
	switch inv.mode {
	case "c":
		if inv.name != "" {
			sh.zero = inv.name
		}
		sh.sourceKind = "c"
	case "script":
		sh.zero = inv.script
		sh.sourceKind = "script"
	case "stdin":
		sh.sourceKind = "stdin"
	}
	// rc/profile sourcing at invocation: login reads the profile
	// (~/.casu-shellrc), interactive reads the rc (same file, or
	// --rcfile instead), --noprofile/--norc skip their half,
	// posix interactive reads $ENV unless privileged
	sh.sourceStartupFiles(inv)
	// orient injection: non-interactive entry only; interactive
	// gets the stderr prompt in the loop
	sh.orientInject = !sh.interactive
	switch inv.mode {
	case "c":
		sh.maybeLaunchBanner()
		return sh.finish(sh.runLine(inv.cmd))
	case "script":
		if info, err := os.Stat(inv.script); err == nil && info.IsDir() {
			fmt.Fprintf(stderr, "cash: %s: Is a directory\n", inv.script)
			return 126
		}
		b, err := os.ReadFile(inv.script)
		if err != nil {
			fmt.Fprintf(stderr, "cash: %s: %s\n", inv.script, errText(err))
			if os.IsPermission(err) {
				return 126
			}
			return 127
		}
		return sh.finish(sh.runLine(string(b)))
	default: // stdin
		if sh.interactive {
			return sh.finish(sh.runInteractive(stdin, stderr))
		}
		b, _ := io.ReadAll(stdin)
		if len(strings.TrimSpace(string(b))) == 0 {
			// still honor -n/-v shape: nothing to parse/print
			return sh.finish(0)
		}
		return sh.finish(sh.runLine(string(b)))
	}
}

// dumpSource resolves the text --dump-strings scans.
func dumpSource(inv *invocation, stdin io.Reader, stderr io.Writer) (string, string, int) {
	switch inv.mode {
	case "c":
		return inv.cmd, "-c", -1
	case "script":
		b, err := os.ReadFile(inv.script)
		if err != nil {
			fmt.Fprintf(stderr, "cash: %s: %s\n", inv.script, errText(err))
			return "", "", 127
		}
		return string(b), inv.script, -1
	default:
		b, _ := io.ReadAll(stdin)
		return string(b), "-", -1
	}
}

// sourceStartupFiles implements --norc/--noprofile/--rcfile/
// --init-file and posix $ENV. missing rcfile warns and
// continues (spec); missing default rc is silent. BASH_ENV is
// deliberately not sourced: cash is not bash, and the casu
// BASH_ENV hook exists to route bash into cash, not to run
// inside it. privileged mode ignores ENV and function import.
func (sh *shell) sourceStartupFiles(inv *invocation) {
	savedInject := sh.orientInject
	sh.orientInject = false
	defer func() { sh.orientInject = savedInject }()
	sourced := map[string]bool{}
	source := func(path string, warnMissing bool) {
		if path == "" || sourced[path] {
			return
		}
		sourced[path] = true
		b, err := os.ReadFile(path)
		if err != nil {
			if warnMissing {
				fmt.Fprintf(sh.stderr, "cash: %s: %s\n", path, errText(err))
			}
			return
		}
		sh.runProgram(string(b), "rc")
		sh.exitFlag = false
		sh.returnFlag = false
	}
	rcPath := filepath.Join(os.Getenv("HOME"), ".casu-shellrc")
	if _, err := os.Stat(rcPath); err != nil {
		// root login: passwd home /root does not persist,
		// workspace home does (effectiveHome)
		rcPath = filepath.Join(effectiveHome(), ".casu-shellrc")
	}
	if sh.opts.posix && sh.interactive && !inv.rcfileSet {
		// posix interactive reads $ENV only, never the rc;
		// privileged ignores ENV too
		if !sh.opts.privileged {
			if envFile := os.Getenv("ENV"); envFile != "" {
				source(expandTildePath(envFile), false)
			}
		}
		if !inv.login {
			return
		}
	}
	if inv.rcfileSet && sh.interactive && !inv.norc {
		source(expandTildePath(inv.rcfile), true)
		if inv.login && !inv.noprofile {
			source(rcPath, false)
		}
		return
	}
	wantProfile := inv.login && !inv.noprofile
	wantRc := sh.interactive && !inv.norc
	if wantProfile || wantRc {
		source(rcPath, false)
	}
}

func expandTildePath(p string) string {
	if p == "~" {
		return os.Getenv("HOME")
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(os.Getenv("HOME"), p[2:])
	}
	return p
}

// importFunctions defines functions exported via BASH_FUNC_name%%
// environment entries (bash function import; skipped under -p).
func (sh *shell) importFunctions() {
	sh.ensureInit()
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, "BASH_FUNC_") || !strings.HasSuffix(k, "%%") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(k, "BASH_FUNC_"), "%%")
		if !validName(name) {
			continue
		}
		body := strings.TrimSpace(v)
		body = strings.TrimPrefix(body, "()")
		body = strings.TrimSpace(body)
		body = strings.TrimPrefix(body, "{")
		body = strings.TrimSuffix(strings.TrimSpace(body), "}")
		if prog, err := parseProgramOpts(body, sh); err == nil {
			sh.funcs[name] = prog
		}
	}
}

func testBuiltin(args []string) int {
	sh := &shell{}
	sh.ensureInit()
	return sh.testBuiltinShell(args)
}

// testBuiltinShell: test / [ with -a -o ! ( ) grouping, file,
// string, and integer primaries, -v var, -o option.
func (sh *shell) testBuiltinShell(args []string) int {
	for len(args) > 0 && args[len(args)-1] == "]" {
		args = args[:len(args)-1]
	}
	if len(args) == 0 {
		return 1
	}
	p := &testParser{sh: sh, args: args}
	v := p.parseOr()
	if p.pos != len(args) {
		// trailing junk: bash errors; be lenient only for ]
		if !(p.pos == len(args)-1 && args[p.pos] == "]") {
			return 2
		}
	}
	if v {
		return 0
	}
	return 1
}

type testParser struct {
	sh   *shell
	args []string
	pos  int
}

func (p *testParser) peek() string {
	if p.pos < len(p.args) {
		return p.args[p.pos]
	}
	return ""
}
func (p *testParser) parseOr() bool {
	v := p.parseAnd()
	for p.peek() == "-o" {
		p.pos++
		r := p.parseAnd()
		v = v || r
	}
	return v
}
func (p *testParser) parseAnd() bool {
	v := p.parseUnary()
	for p.peek() == "-a" {
		p.pos++
		r := p.parseUnary()
		v = v && r
	}
	return v
}
func (p *testParser) parseUnary() bool {
	if p.peek() == "!" {
		p.pos++
		return !p.parseUnary()
	}
	if p.peek() == "(" {
		p.pos++
		v := p.parseOr()
		if p.peek() == ")" {
			p.pos++
		}
		return v
	}
	return p.parsePrimary()
}

func (p *testParser) parsePrimary() bool {
	rest := p.args[p.pos:]
	if len(rest) == 0 {
		return false
	}
	// binary primaries: a OP b, when OP is a known operator and
	// what follows is not another -a/-o continuation ambiguity
	if len(rest) >= 3 && isTestBinaryOp(rest[1]) {
		a, op, b := rest[0], rest[1], rest[2]
		p.pos += 3
		return testBinary(p.sh, a, op, b)
	}
	if len(rest) >= 2 && isTestUnaryOp(rest[0]) {
		op, a := rest[0], rest[1]
		p.pos += 2
		return testUnary(p.sh, op, a)
	}
	p.pos++
	return rest[0] != ""
}

func isTestBinaryOp(op string) bool {
	switch op {
	case "=", "==", "!=", "<", ">", "-eq", "-ne", "-lt", "-le",
		"-gt", "-ge", "-nt", "-ot", "-ef", "=~":
		return true
	}
	return false
}
func isTestUnaryOp(op string) bool {
	switch op {
	case "-z", "-n", "-e", "-f", "-d", "-r", "-w", "-x", "-s",
		"-L", "-h", "-b", "-c", "-p", "-S", "-g", "-u", "-k",
		"-O", "-G", "-N", "-t", "-v", "-o", "-R":
		return true
	}
	return false
}

func testUnary(sh *shell, op, a string) bool {
	switch op {
	case "-z":
		return a == ""
	case "-n":
		return a != ""
	case "-v":
		return sh.varIsset(a)
	case "-o":
		if def := optionByName(a); def != nil {
			return def.get(&sh.opts)
		}
		return false
	case "-t":
		fd, err := strconv.Atoi(a)
		if err != nil {
			return false
		}
		var f *os.File
		switch fd {
		case 0:
			f = os.Stdin
		case 1:
			f = os.Stdout
		case 2:
			f = os.Stderr
		default:
			return false
		}
		return isTTY(f)
	}
	info, err := os.Stat(a)
	if op == "-L" || op == "-h" {
		linfo, lerr := os.Lstat(a)
		return lerr == nil && linfo.Mode()&os.ModeSymlink != 0
	}
	if err != nil {
		return false
	}
	switch op {
	case "-e":
		return true
	case "-f":
		return info.Mode().IsRegular()
	case "-d":
		return info.IsDir()
	case "-s":
		return info.Size() > 0
	case "-r":
		return info.Mode()&0o444 != 0
	case "-w":
		return info.Mode()&0o222 != 0
	case "-x":
		return info.Mode()&0o111 != 0
	case "-b":
		return info.Mode()&os.ModeDevice != 0 && info.Mode()&os.ModeCharDevice == 0
	case "-c":
		return info.Mode()&os.ModeCharDevice != 0
	case "-p":
		return info.Mode()&os.ModeNamedPipe != 0
	case "-S":
		return info.Mode()&os.ModeSocket != 0
	case "-g":
		return info.Mode()&os.ModeSetgid != 0
	case "-u":
		return info.Mode()&os.ModeSetuid != 0
	case "-k":
		return info.Mode()&os.ModeSticky != 0
	case "-O":
		return true // owned by euid check approximated: stat succeeded as us
	case "-G":
		return true
	case "-N":
		return info.ModTime().After(info.ModTime())
	}
	return false
}

func testBinary(sh *shell, a, op, b string) bool {
	switch op {
	case "=", "==":
		// in [ ], = is literal; pattern matching is [[ ]] only
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case ">":
		return a > b
	case "=~":
		matched, err := regexp.MatchString(b, a)
		return err == nil && matched
	case "-nt", "-ot", "-ef":
		ia, ea := os.Stat(a)
		ib, eb := os.Stat(b)
		if op == "-ef" {
			return ea == nil && eb == nil && os.SameFile(ia, ib)
		}
		if ea != nil {
			return false
		}
		if eb != nil {
			return op == "-nt"
		}
		if op == "-nt" {
			return ia.ModTime().After(ib.ModTime())
		}
		return ia.ModTime().Before(ib.ModTime())
	}
	ai, aerr := strconv.Atoi(a)
	bi, berr := strconv.Atoi(b)
	if aerr != nil || berr != nil {
		return false
	}
	switch op {
	case "-eq":
		return ai == bi
	case "-ne":
		return ai != bi
	case "-lt":
		return ai < bi
	case "-le":
		return ai <= bi
	case "-gt":
		return ai > bi
	case "-ge":
		return ai >= bi
	}
	return false
}
