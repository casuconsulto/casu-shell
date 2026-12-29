// casu-shell: posix-surface shell, structured-object pipelines,
// every command classified, transition-validated, recorded.
// slice 1: parser subset, executor, enrichers, casu transition table.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	env        map[string]string
	args       []string
	redirect   map[string]string // > >> < 2>
	mergeErr   bool
	heredoc    string
	hasHeredoc bool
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

func isWriteCmd(s string) bool {
	switch filepath.Base(s) {
	case "cp", "mv", "mkdir", "touch", "chmod", "chown", "tee", "dd", "ln":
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
	returnFlag   bool
	surfaced     map[string]bool
	ext          *extHost
	depth        int
	interactive  bool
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
	lastCmd           string
	lastClass         string
	lastCmdExit       int
	orientShown       bool
	orientInject      bool // non-interactive entry: prompt into stdout
	session           string
	orientDoneSession bool // casu orient ran in this session
	launchBannerShown bool // CASU_SHELL_LAUNCH_STDOUT banner printed
	xtrace            bool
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
	sh.sessionID()
}

func (sh *shell) runLine(line string) int {
	if code, handled := sh.runLineOrientInject(line); handled {
		return code
	}
	return sh.runLineInner(line)
}

func (sh *shell) runLineInner(line string) int {
	if strings.TrimSpace(line) == "" {
		return sh.lastExit
	}
	sh.ensureInit()
	sh.refreshState()
	prog, err := parseProgram(line)
	if err != nil {
		fmt.Fprintln(sh.stderr, "casu-shell:", err)
		return 2
	}
	sh.depth++
	_, exit := prog.exec(sh, value{nil, "", "text"})
	sh.depth--
	if sh.exitFlag {
		exit = sh.exitCode
	}
	sh.lastExit = exit
	return exit
}

func (sh *shell) runSimple(sn *simpleNode, in value) (value, int) {
	var args []string
	for _, w := range sn.words {
		args = append(args, sh.expandWord(w)...)
	}
	redir := map[string]string{}
	for k, v := range sn.redir {
		expanded := sh.expandWord(v)
		if len(expanded) > 0 {
			redir[k] = expanded[0]
		}
	}
	cmd := &command{env: map[string]string{}, args: args, redirect: redir, mergeErr: sn.merge}
	if sn.heredoc != nil {
		cmd.heredoc = sh.heredocText(sn.heredoc)
		cmd.hasHeredoc = true
		if in.objects == nil && in.text == "" {
			in = value{nil, cmd.heredoc, "text"}
		}
	}
	for len(cmd.args) > 0 {
		if k, v, ok := strings.Cut(cmd.args[0], "="); ok && validName(k) {
			cmd.env[k] = v
			cmd.args = cmd.args[1:]
			continue
		}
		break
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
	if sh.xtrace && len(cmd.args) > 0 {
		ps4 := os.Getenv("PS4")
		if ps4 == "" {
			ps4 = "+ "
		}
		fmt.Fprintln(sh.stderr, ps4+strings.Join(cmd.args, " "))
	}
	out, code := sh.execCmd(cmd, in)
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
	record(map[string]any{"ts": start.Format(time.RFC3339), "cmd": strings.Join(cmd.args, " "), "class": class, "verdict": "valid", "doc": doc, "cwd": cwd, "exit": code, "ms": time.Since(start).Milliseconds(), "kind": out.kind, "sha256": hex.EncodeToString(sum[:]), "doctor": sh.doctor, "tx": sh.tx})
	sh.lastExit = code
	if len(cmd.args) > 0 && cmd.args[0] != "friction" {
		sh.lastCmd, sh.lastClass, sh.lastCmdExit = strings.Join(cmd.args, " "), class, code
	}
	// emit only at top level pipeline end: caller pipeNode passes through;
	// simple commands emit here unless piped (depth marker via in.kind)
	sh.emit(cmd, out)
	return out, code
}

func (sh *shell) emit(cmd *command, out value) {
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
	fmt.Fprint(sh.stdout, text)
}

func isBuiltin(name string) bool {
	switch name {
	case "cd", "export", "pwd", "echo", "break", "return", "shift", "local",
		"declare", "typeset", "set", "test", "[", "true", "false", "count",
		"json", "where", "trap", "jobs", "fg", "bg", "wait", "kill", "exit",
		"exec", "command", "type", "alias", "unalias", "umask", "hash",
		"readonly", "read", "eval", ".", "source", "friction", "rag":
		return true
	}
	return false
}

// read [var...]: one line from heredoc/pipeline stdin, split on blanks.
func (sh *shell) readBuiltin(args []string, in value) (value, int) {
	var vars []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		vars = append(vars, a)
	}
	if len(vars) == 0 {
		vars = []string{"REPLY"}
	}
	src := sh.pendingStdin
	if src == "" && in.text != "" && in.text != sh.lastReadSrc {
		src = in.text
		sh.lastReadSrc = in.text
	}
	if src == "" {
		sh.lastReadSrc = ""
		return value{nil, "", "text"}, 1
	}
	line, rest, _ := strings.Cut(src, "\n")
	sh.pendingStdin = rest
	fields := strings.Fields(line)
	for i, v := range vars {
		if i == len(vars)-1 && len(fields) > i {
			sh.vars[v] = strings.Join(fields[i:], " ")
		} else if i < len(fields) {
			sh.vars[v] = fields[i]
		} else {
			sh.vars[v] = ""
		}
	}
	return value{nil, "", "text"}, 0
}

func (sh *shell) execCmd(cmd *command, in value) (value, int) {
	if len(cmd.args) == 0 {
		for k, v := range cmd.env {
			sh.vars[k] = v
		}
		return value{nil, "", "text"}, 0
	}
	if body, ok := sh.funcs[cmd.args[0]]; ok {
		saved := sh.positional
		sh.positional = cmd.args[1:]
		out, code := body.exec(sh, in)
		if out.objects == nil {
			out.text = "" // already emitted by inner commands
		}
		sh.positional = saved
		sh.returnFlag = false
		return out, code
	}
	if out, code, ok := sh.extBuiltin(cmd, in); ok {
		return out, code
	}
	switch cmd.args[0] {
	case "cd":
		dir := os.Getenv("HOME")
		if len(cmd.args) > 1 {
			dir = cmd.args[1]
		}
		if err := os.Chdir(dir); err != nil {
			fmt.Fprintln(sh.stderr, "cd:", err)
			return value{nil, "", "text"}, 1
		}
		return value{nil, "", "text"}, 0
	case "export":
		for _, a := range cmd.args[1:] {
			if k, v, ok := strings.Cut(a, "="); ok {
				os.Setenv(k, v)
				sh.vars[k] = v
			}
		}
		return value{nil, "", "text"}, 0
	case "friction":
		return sh.frictionBuiltin(cmd.args[1:])
	case "rag":
		return sh.ragBuiltin(cmd.args[1:])
	case "pwd":
		cwd, _ := os.Getwd()
		return value{nil, cwd + "\n", "text"}, 0
	case "echo":
		return value{nil, strings.Join(cmd.args[1:], " ") + "\n", "text"}, 0
	case "break":
		sh.breakFlag = true
		return value{nil, "", "text"}, 0
	case "return":
		sh.returnFlag = true
		if len(cmd.args) > 1 {
			n, _ := strconv.Atoi(cmd.args[1])
			return value{nil, "", "text"}, n
		}
		return value{nil, "", "text"}, sh.lastExit
	case "shift":
		if len(sh.positional) > 0 {
			sh.positional = sh.positional[1:]
		}
		return value{nil, "", "text"}, 0
	case "local", "declare", "typeset":
		for _, a := range cmd.args[1:] {
			if k, v, ok := strings.Cut(a, "="); ok {
				sh.vars[k] = v
			}
		}
		return value{nil, "", "text"}, 0
	case "set":
		for i := 1; i < len(cmd.args); i++ {
			a := cmd.args[i]
			switch {
			case a == "--":
				sh.positional = cmd.args[i+1:]
				i = len(cmd.args)
			case a == "-o" || a == "+o":
				if i+1 < len(cmd.args) && cmd.args[i+1] == "xtrace" {
					sh.xtrace = a == "-o"
				}
				i++
			case strings.HasPrefix(a, "-") && strings.Contains(a, "x"):
				sh.xtrace = true
			case strings.HasPrefix(a, "+") && strings.Contains(a, "x"):
				sh.xtrace = false
			}
		}
		return value{nil, "", "text"}, 0
	case "eval":
		return value{nil, "", "text"}, sh.runLine(strings.Join(cmd.args[1:], " "))
	case ".", "source":
		if len(cmd.args) < 2 {
			return value{nil, "", "text"}, 1
		}
		b, err := os.ReadFile(cmd.args[1])
		if err != nil {
			fmt.Fprintln(sh.stderr, "source:", err)
			return value{nil, "", "text"}, 1
		}
		return value{nil, "", "text"}, sh.runLine(string(b))
	case "test", "[":
		return value{nil, "", "text"}, testBuiltin(cmd.args[1:])
	case "true":
		return value{nil, "", "text"}, 0
	case "false":
		return value{nil, "", "text"}, 1
	case "trap":
		return sh.trapBuiltin(cmd.args[1:])
	case "jobs":
		return sh.jobsBuiltin(cmd.args[1:])
	case "fg":
		return sh.fgBuiltin(cmd.args[1:])
	case "bg":
		return sh.bgBuiltin(cmd.args[1:])
	case "wait":
		return sh.waitBuiltin(cmd.args[1:])
	case "kill":
		return sh.killBuiltin(cmd.args[1:])
	case "exit":
		sh.exitFlag = true
		sh.exitCode = sh.lastExit
		if len(cmd.args) > 1 {
			if n, err := strconv.Atoi(cmd.args[1]); err == nil {
				sh.exitCode = n
			}
		}
		return value{nil, "", "text"}, sh.exitCode
	case "exec":
		if len(cmd.args) < 2 {
			return value{nil, "", "text"}, 0
		}
		path, err := exec.LookPath(cmd.args[1])
		if err != nil {
			fmt.Fprintln(sh.stderr, "exec:", err)
			return value{nil, "", "text"}, 127
		}
		sh.runExitTrap()
		syscall.Exec(path, cmd.args[1:], os.Environ())
		return value{nil, "", "text"}, 127
	case "command":
		args := cmd.args[1:]
		if len(args) > 0 && args[0] == "-v" {
			if len(args) < 2 {
				return value{nil, "", "text"}, 1
			}
			if isBuiltin(args[1]) {
				return value{nil, args[1] + "\n", "text"}, 0
			}
			if path, err := exec.LookPath(args[1]); err == nil {
				return value{nil, path + "\n", "text"}, 0
			}
			return value{nil, "", "text"}, 1
		}
		if len(args) == 0 {
			return value{nil, "", "text"}, 0
		}
		sub := *cmd
		sub.args = args
		return sh.execCmd(&sub, in)
	case "type":
		if len(cmd.args) < 2 {
			return value{nil, "", "text"}, 1
		}
		if isBuiltin(cmd.args[1]) {
			return value{nil, cmd.args[1] + " is a shell builtin\n", "text"}, 0
		}
		if path, err := exec.LookPath(cmd.args[1]); err == nil {
			return value{nil, cmd.args[1] + " is " + path + "\n", "text"}, 0
		}
		fmt.Fprintf(sh.stderr, "type: %s: not found\n", cmd.args[1])
		return value{nil, "", "text"}, 1
	case "alias", "unalias", "umask", "hash", "readonly":
		return value{nil, "", "text"}, 0
	case "read":
		return sh.readBuiltin(cmd.args[1:], in)
	case "count":
		n := 0
		if in.objects != nil {
			n = len(in.objects)
		} else if strings.TrimSpace(in.text) != "" {
			n = len(strings.Split(strings.TrimRight(in.text, "\n"), "\n"))
		}
		return value{[]map[string]any{{"count": n}}, "", "count"}, 0
	case "json":
		if in.objects != nil {
			b, _ := json.Marshal(in.objects)
			return value{nil, string(b) + "\n", "text"}, 0
		}
		return in, 0
	case "where":
		// where key=value
		if len(cmd.args) < 2 || in.objects == nil {
			return in, 0
		}
		k, v, _ := strings.Cut(cmd.args[1], "=")
		var objs []map[string]any
		for _, o := range in.objects {
			if fmt.Sprintf("%v", o[k]) == v {
				objs = append(objs, o)
			}
		}
		return value{objs, "", in.kind}, 0
	}
	c := exec.Command(cmd.args[0], cmd.args[1:]...)
	env := append(os.Environ(), "CASU_SHELL_SESSION_ID="+sh.sessionID())
	for k, v := range cmd.env {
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
	}
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	if cmd.mergeErr {
		c.Stderr = &stdout
	} else if target, ok := cmd.redirect["2>"]; ok {
		f, _ := os.Create(target)
		if f != nil {
			defer f.Close()
			c.Stderr = f
		}
	} else {
		c.Stderr = &stderr
	}
	err := c.Start()
	if err == nil {
		if sh.jobRef != nil {
			sh.jobRef.setProc(c.Process)
		}
		err = c.Wait()
	}
	if stderr.Len() > 0 {
		fmt.Fprint(sh.stderr, stderr.String())
	}
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
			if code < 0 {
				if ws, ok := ee.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					code = 128 + int(ws.Signal())
				} else {
					code = 1
				}
			}
		} else {
			fmt.Fprintln(sh.stderr, "casu-shell:", err)
			code = 127
		}
	}
	_ = strconv.Itoa
	if v, ok := sh.extEnrich(cmd, stdout.String()); ok {
		return v, code
	}
	return enrich(cmd, stdout.String()), code
}

// doctorCheck verifies binary/shells/passwd for the installed shell.
func doctorCheck() int {
	exe, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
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
	info, err := os.Stat(exe)
	check("binary", err == nil && info.Mode()&0o111 != 0, exe)
	shells, _ := os.ReadFile("/etc/shells")
	inShells := false
	bashInShells := false
	for _, line := range strings.Split(string(shells), "\n") {
		if strings.TrimSpace(line) == exe {
			inShells = true
		}
		if strings.TrimSpace(line) == "/bin/bash" {
			bashInShells = true
		}
	}
	check("shells-entry", inShells, exe+" in /etc/shells")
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
	check("passwd-login-shell", loginShell == exe, user+" shell="+loginShell)
	// smoke: -c stdout must be exactly the command output
	out, err := exec.Command(exe, "-c", "echo casu-shell-ok").Output()
	check("smoke-c", err == nil && string(out) == "casu-shell-ok\n", fmt.Sprintf("stdout=%q", string(out)))
	if fail > 0 {
		return 1
	}
	return 0
}

func main() {
	if base := filepath.Base(os.Args[0]); shimNames[base] {
		os.Exit(runShim(base, os.Args[1:]))
	}
	if len(os.Args) > 2 && os.Args[1] == "shim" && shimNames[os.Args[2]] {
		os.Exit(runShim(os.Args[2], os.Args[3:]))
	}
	if len(os.Args) > 2 && os.Args[1] == "surface" {
		surfaceOnce(os.Args[2])
		return
	}
	table, err := loadTable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "casu-shell: transition table:", err)
		os.Exit(2)
	}
	st := fetchState()
	sh := &shell{table: table, doctor: st.Doctor, tx: st.Tx, stdout: os.Stdout, stderr: os.Stderr,
		vars: map[string]string{}, funcs: map[string]node{}, surfaced: map[string]bool{}}
	sh.ensureInit()
	os.Setenv("CASU_SHELL_SESSION_ID", sh.sessionID())
	// ensure ~/.local/bin on PATH for login use
	if home := effectiveHome(); home != "" {
		localBin := filepath.Join(home, ".local/bin")
		if !strings.Contains(":"+os.Getenv("PATH")+":", ":"+localBin+":") {
			os.Setenv("PATH", localBin+":"+os.Getenv("PATH"))
		}
	}
	args := os.Args[1:]
	login := strings.HasPrefix(filepath.Base(os.Args[0]), "-")
	interactive := false
	// flag parsing: -c cmd [name args...], -l/--login, -i, --doctor,
	// --version; bash-compat flags accepted (-e -u -x -s -o opt) so a
	// login invocation never dies on an unfamiliar flag.
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "--doctor":
			os.Exit(doctorCheck())
		case a == "--version" || a == "-V":
			fmt.Println("casu-shell slice3")
			os.Exit(0)
		case a == "-h" || a == "--help":
			fmt.Println("usage: casu-shell [-l] [-i] [-c command [name args...]] [script args...] | --doctor")
			os.Exit(0)
		case a == "-c":
			if len(args) < 2 {
				fmt.Fprintln(os.Stderr, "casu-shell: -c requires a command")
				os.Exit(2)
			}
			sh.interactive = interactive
			if len(args) > 2 {
				sh.zero = args[2]
				sh.positional = args[3:]
			}
			// -c: no banner; conventions/recording never touch
			// stdout, stderr only refusals. sole exception: the
			// orient prompt is injected into the first non-trivial
			// command's buffered stdout until casu orient runs
			// (orient.go) — stdout is what agent harnesses surface.
			sh.orientInject = true
			// opt-in test flag: launch banner on stdout before
			// the command runs, empty command included (launch.go)
			sh.maybeLaunchBanner()
			os.Exit(sh.finish(sh.runLine(args[1])))
		case a == "-l" || a == "--login":
			login = true
			args = args[1:]
		case a == "-i":
			interactive = true
			args = args[1:]
		case a == "-s" || a == "-e" || a == "-u" || a == "-x" || a == "--noprofile" || a == "--norc":
			if a == "-x" {
				sh.xtrace = true
			}
			args = args[1:]
		case a == "-o":
			args = args[1:]
			if len(args) > 0 {
				args = args[1:]
			}
		case a == "--":
			args = args[1:]
			goto scriptOrStdin
		case strings.HasPrefix(a, "-") && len(a) > 1 && !strings.Contains(a, "/"):
			// combined short flags, e.g. -lc, -ic, -li
			consumed := true
			for i := 1; i < len(a); i++ {
				switch a[i] {
				case 'l':
					login = true
				case 'i':
					interactive = true
				case 'x':
					sh.xtrace = true
				case 'e', 'u', 's':
				case 'c':
					// rest of arg or next arg is the command
					var cmdStr string
					var rest []string
					if i+1 < len(a) {
						cmdStr = a[i+1:]
						rest = args[1:]
					} else if len(args) > 1 {
						cmdStr = args[1]
						rest = args[2:]
					} else {
						fmt.Fprintln(os.Stderr, "casu-shell: -c requires a command")
						os.Exit(2)
					}
					sh.interactive = interactive
					if len(rest) > 0 {
						sh.zero = rest[0]
						sh.positional = rest[1:]
					}
					sh.orientInject = true
					sh.maybeLaunchBanner()
					os.Exit(sh.finish(sh.runLine(cmdStr)))
				default:
					consumed = false
				}
			}
			if !consumed {
				fmt.Fprintf(os.Stderr, "casu-shell: unknown option %s\n", a)
				os.Exit(2)
			}
			args = args[1:]
		default:
			goto scriptOrStdin
		}
	}
scriptOrStdin:
	if login || interactive {
		// source our own rc only, never bash rc/profile (pollution +
		// bashisms). missing rc is fine.
		for _, rc := range []string{filepath.Join(effectiveHome(), ".casu-shellrc")} {
			if b, err := os.ReadFile(rc); err == nil {
				sh.runLine(string(b))
				sh.exitFlag = false
			}
		}
	}
	// script + piped stdin are non-interactive: orient injection
	// into stdout applies. interactive keeps stderr (runInteractive).
	sh.orientInject = true
	if len(args) >= 1 {
		b, err := os.ReadFile(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		sh.zero = args[0]
		sh.positional = args[1:]
		os.Exit(sh.finish(sh.runLine(string(b))))
	}
	if interactive || isTTY(os.Stdin) {
		os.Exit(sh.finish(sh.runInteractive(os.Stdin, os.Stderr)))
	}
	// piped stdin: whole program at once (heredocs/multiline intact)
	b, _ := io.ReadAll(os.Stdin)
	if len(strings.TrimSpace(string(b))) == 0 {
		os.Exit(sh.finish(0))
	}
	os.Exit(sh.finish(sh.runLine(string(b))))
}

func testBuiltin(args []string) int {
	for len(args) > 0 && args[len(args)-1] == "]" {
		args = args[:len(args)-1]
	}
	if len(args) == 0 {
		return 1
	}
	if args[0] == "!" {
		if testBuiltin(args[1:]) == 0 {
			return 1
		}
		return 0
	}
	if len(args) == 1 {
		if args[0] != "" {
			return 0
		}
		return 1
	}
	if len(args) == 2 {
		switch args[0] {
		case "-z":
			if args[1] == "" {
				return 0
			}
		case "-n":
			if args[1] != "" {
				return 0
			}
		case "-e", "-f", "-d":
			info, err := os.Stat(args[1])
			if err == nil && (args[0] == "-e" || (args[0] == "-f") == !info.IsDir()) {
				return 0
			}
		}
		return 1
	}
	if len(args) == 3 {
		a, b := args[0], args[2]
		ai, aerr := strconv.Atoi(a)
		bi, berr := strconv.Atoi(b)
		switch args[1] {
		case "=", "==":
			if a == b {
				return 0
			}
		case "!=":
			if a != b {
				return 0
			}
		case "-eq":
			if aerr == nil && berr == nil && ai == bi {
				return 0
			}
		case "-ne":
			if ai != bi {
				return 0
			}
		case "-lt":
			if ai < bi {
				return 0
			}
		case "-le":
			if ai <= bi {
				return 0
			}
		case "-gt":
			if ai > bi {
				return 0
			}
		case "-ge":
			if ai >= bi {
				return 0
			}
		}
	}
	return 1
}
