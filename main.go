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
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
	env      map[string]string
	args     []string
	redirect map[string]string // > >> < 2>
	mergeErr bool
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
	switch {
	case a[0] == "git" && len(a) > 1 && a[1] == "push":
		return "git-push"
	case a[0] == "ssh" || a[0] == "scp":
		return "ssh"
	case strings.Contains(a[0], "driver") || a[0] == "deploy":
		return "deploy"
	case strings.Contains(a[0], "dns"):
		return "dns"
	case a[0] == "rm":
		return "rm"
	case len(cmd.redirect) > 0 && (cmd.redirect[">"] != "" || cmd.redirect[">>"] != ""):
		return "write"
	case isWriteCmd(a[0]):
		return "write"
	default:
		return "read"
	}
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
	DefaultValid bool `json:"default_valid"`
}

func loadTable() (*transitionTable, error) {
	path := os.Getenv("CASU_SHELL_TRANSITIONS")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, "workspace/casu/transitions.json")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var t transitionTable
	return &t, json.Unmarshal(b, &t)
}

func (t *transitionTable) validate(class, doctor, tx string) (bool, string) {
	cls, ok := t.Classes[class]
	if !ok {
		return false, fmt.Sprintf("unknown command class %q: no transition table entry (casu transitions.json)", class)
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

func (v value) render() string {
	if v.objects == nil {
		return v.text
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

// enrichers: dispatch by command pattern; text fallback envelope.
func enrich(cmd *command, out string) value {
	if len(cmd.args) > 0 {
		switch {
		case filepath.Base(cmd.args[0]) == "ls":
			var objs []map[string]any
			for _, line := range strings.Fields(out) {
				objs = append(objs, map[string]any{"name": line})
			}
			return value{objs, out, "ls-entry"}
		case cmd.args[0] == "git" && len(cmd.args) > 1 && cmd.args[1] == "status":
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
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".local/share/casu-shell/history.jsonl")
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
	table      *transitionTable
	doctor     string
	tx         string
	stdout     io.Writer
	stderr     io.Writer
	vars       map[string]string
	funcs      map[string]node
	positional []string
	lastExit   int
	breakFlag  bool
	returnFlag bool
	surfaced   map[string]bool
	ext        *extHost
	depth      int
}

func (sh *shell) runLine(line string) int {
	if strings.TrimSpace(line) == "" {
		return sh.lastExit
	}
	if sh.vars == nil {
		sh.vars = map[string]string{}
	}
	if sh.funcs == nil {
		sh.funcs = map[string]node{}
	}
	if sh.surfaced == nil {
		sh.surfaced = map[string]bool{}
	}
	prog, err := parseProgram(line)
	if err != nil {
		fmt.Fprintln(sh.stderr, "casu-shell:", err)
		return 2
	}
	sh.depth++
	_, exit := prog.exec(sh, value{nil, "", "text"})
	sh.depth--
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
	if sh.table != nil {
		if cls, ok := sh.table.Classes[class]; ok && cls.StateChanging {
			sh.surfaceConventions(class)
		}
		if ok, msg := sh.table.validate(class, sh.doctor, sh.tx); !ok {
			fmt.Fprintln(sh.stderr, "casu-shell: refused:", msg)
			record(map[string]any{"ts": start.Format(time.RFC3339), "cmd": strings.Join(args, " "), "class": class, "refused": msg, "exit": 126, "doctor": sh.doctor, "tx": sh.tx})
			sh.lastExit = 126
			return value{nil, "", "text"}, 126
		}
	}
	out, code := sh.execCmd(cmd, in)
	sum := sha256.Sum256([]byte(out.render()))
	cwd, _ := os.Getwd()
	record(map[string]any{"ts": start.Format(time.RFC3339), "cmd": strings.Join(cmd.args, " "), "class": class, "cwd": cwd, "exit": code, "ms": time.Since(start).Milliseconds(), "kind": out.kind, "sha256": hex.EncodeToString(sum[:]), "doctor": sh.doctor, "tx": sh.tx})
	sh.lastExit = code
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
		return value{nil, "", "text"}, 0
	case "test", "[":
		return value{nil, "", "text"}, testBuiltin(cmd.args[1:])
	case "true":
		return value{nil, "", "text"}, 0
	case "false":
		return value{nil, "", "text"}, 1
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
	env := os.Environ()
	for k, v := range cmd.env {
		env = append(env, k+"="+v)
	}
	c.Env = env
	if target, ok := cmd.redirect["<"]; ok {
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
	err := c.Run()
	if stderr.Len() > 0 {
		fmt.Fprint(sh.stderr, stderr.String())
	}
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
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

func main() {
	table, err := loadTable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "casu-shell: transition table:", err)
		os.Exit(2)
	}
	st := fetchState()
	sh := &shell{table: table, doctor: st.Doctor, tx: st.Tx, stdout: os.Stdout, stderr: os.Stderr,
		vars: map[string]string{}, funcs: map[string]node{}, surfaced: map[string]bool{}}
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "-c" {
		os.Exit(sh.runLine(args[1]))
	}
	if len(args) >= 1 {
		b, err := os.ReadFile(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(sh.runLine(string(b)))
	}
	sc := bufio.NewScanner(os.Stdin)
	exit := 0
	for sc.Scan() {
		exit = sh.runLine(sc.Text())
	}
	os.Exit(exit)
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
