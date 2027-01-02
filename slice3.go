package main

// slice 3: heredoc, case/esac, trap, job control, interactive prompt.
// -c contract: nothing on stdout but command output — sole
// exception, the orient prompt injected into the first non-trivial
// command's buffered stdout until casu orient runs (orient.go);
// stderr only refusals/errors (conventions surfacing interactive-only).

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---------- heredoc ----------

type heredocSpec struct {
	body   string
	expand bool
}

const heredocPrefix = "__casu_heredoc_"

// extractHeredocs rewrites <<[-]DELIM (quoted or not) in src to
// < __casu_heredoc_N__ and collects bodies in order. line-oriented:
// bodies start on the next line, end at a line equal to DELIM
// (leading tabs stripped for <<-).
func extractHeredocs(src string) (string, []heredocSpec, error) {
	lines := strings.Split(src, "\n")
	var out []string
	var specs []heredocSpec
	type pending struct {
		delim  string
		strip  bool
		expand bool
		body   []string
	}
	var queue []*pending
	for _, line := range lines {
		if len(queue) > 0 {
			p := queue[0]
			cmp := strings.TrimSuffix(line, "\r")
			if p.strip {
				cmp = strings.TrimLeft(cmp, "\t")
			}
			if cmp == p.delim {
				body := ""
				for _, b := range p.body {
					if p.strip {
						b = strings.TrimLeft(b, "\t")
					}
					body += b + "\n"
				}
				specs = append(specs, heredocSpec{body, p.expand})
				queue = queue[1:]
				continue
			}
			p.body = append(p.body, strings.TrimSuffix(line, "\r"))
			continue
		}
		// scan for << outside quotes/comments on this line
		rewritten := line
		searchFrom := 0
		for {
			idx, delim, strip, expand, end, found := findHeredoc(rewritten, searchFrom)
			if !found {
				break
			}
			n := len(specs) + len(queue)
			placeholder := fmt.Sprintf("< %s%d__", heredocPrefix, n)
			rewritten = rewritten[:idx] + placeholder + rewritten[end:]
			searchFrom = idx + len(placeholder)
			queue = append(queue, &pending{delim: delim, strip: strip, expand: expand})
		}
		out = append(out, rewritten)
	}
	if len(queue) > 0 {
		return "", nil, fmt.Errorf("unterminated heredoc %q", queue[0].delim)
	}
	return strings.Join(out, "\n"), specs, nil
}

// findHeredoc locates one <<[-]['"]DELIM['"] at/after from, outside quotes.
func findHeredoc(s string, from int) (idx int, delim string, strip, expand bool, end int, found bool) {
	inS, inD := false, false
	for i := from; i+1 < len(s); i++ {
		c := s[i]
		switch {
		case inS:
			if c == '\'' {
				inS = false
			}
			continue
		case inD:
			if c == '"' {
				inD = false
			}
			continue
		case c == '\'':
			inS = true
			continue
		case c == '"':
			inD = true
			continue
		case c == '#':
			return 0, "", false, false, 0, false
		case c == '\\':
			i++
			continue
		}
		if c != '<' || s[i+1] != '<' {
			continue
		}
		if i+2 < len(s) && s[i+2] == '<' {
			return 0, "", false, false, 0, false // <<< herestring: unsupported, leave for parser error
		}
		j := i + 2
		strip = false
		if j < len(s) && s[j] == '-' {
			strip = true
			j++
		}
		for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
			j++
		}
		expand = true
		var quote byte
		if j < len(s) && (s[j] == '\'' || s[j] == '"') {
			quote = s[j]
			expand = false
			j++
		}
		start := j
		for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9') {
			j++
		}
		if j == start || (s[start] >= '0' && s[start] <= '9') {
			continue // arithmetic shift etc, not a heredoc
		}
		delim = s[start:j]
		if quote != 0 {
			if j >= len(s) || s[j] != quote {
				continue
			}
			j++
		}
		return i, delim, strip, expand, j, true
	}
	return 0, "", false, false, 0, false
}

func heredocIndex(word string) (int, bool) {
	if !strings.HasPrefix(word, heredocPrefix) || !strings.HasSuffix(word, "__") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(word, heredocPrefix), "__"))
	return n, err == nil
}

// expandHeredoc expands $VAR/${}/$(...)/backticks; \$ \` \\ are literal.
func (sh *shell) expandHeredoc(body string) string {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c == '\\' && i+1 < len(body) && (body[i+1] == '$' || body[i+1] == '`' || body[i+1] == '\\'):
			i++
			b.WriteByte(body[i])
		case c == '$' && i+1 < len(body) && body[i+1] == '(':
			depth, j := 0, i
			for j < len(body) {
				if body[j] == '(' {
					depth++
				}
				if body[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
				j++
			}
			if j >= len(body) {
				b.WriteString(body[i:])
				i = len(body)
			} else {
				b.WriteString(sh.subst(body[i+2 : j]))
				i = j
			}
		case c == '$':
			v, n := sh.expandDollar(body[i:])
			b.WriteString(v)
			i += n - 1
		case c == '`':
			j := strings.IndexByte(body[i+1:], '`')
			if j < 0 {
				b.WriteByte(c)
			} else {
				b.WriteString(sh.subst(body[i+1 : i+1+j]))
				i += j + 1
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (sh *shell) heredocText(spec *heredocSpec) string {
	if spec == nil {
		return ""
	}
	if spec.expand {
		return sh.expandHeredoc(spec.body)
	}
	return spec.body
}

// redirNode: compound command with trailing redirects/heredoc.
type redirNode struct {
	body        node
	redir       map[string]string
	merge       bool
	clobber     bool
	stdoutToErr bool
	heredoc     *heredocSpec
	herestring  string
	hasHerestr  bool
}

func (n *redirNode) exec(sh *shell, in value) (value, int) {
	// expand redirect targets once, pre-check noclobber etc
	// before the body runs, as bash
	cmd := &command{env: map[string]string{}, redirect: map[string]string{},
		mergeErr: n.merge, clobber: n.clobber, stdoutToErr: n.stdoutToErr}
	for k, v := range n.redir {
		expanded := sh.expandWord(v)
		if len(expanded) > 1 {
			fmt.Fprintf(sh.stderr, "cash: %s: ambiguous redirect\n", v)
			return value{nil, "", "text"}, 1
		}
		if len(expanded) == 1 {
			cmd.redirect[k] = expanded[0]
		}
	}
	if sh.expandErr != "" {
		return value{nil, "", "text"}, sh.expansionFailure()
	}
	if n.heredoc != nil || n.hasHerestr {
		cmd.hasHeredoc = true
	}
	if code, ok := sh.prepareRedirects(cmd); !ok {
		return value{nil, "", "text"}, code
	}
	if n.heredoc != nil {
		text := sh.heredocText(n.heredoc)
		savedPending, savedSrc := sh.pendingStdin, sh.lastReadSrc
		sh.pendingStdin, sh.lastReadSrc = text, text
		out, code := sh.execRedirBody(n, cmd, value{nil, text, "text"})
		sh.pendingStdin, sh.lastReadSrc = savedPending, savedSrc
		return out, code
	}
	if n.hasHerestr {
		text := sh.expandWordNoSplit(n.herestring) + "\n"
		savedPending, savedSrc := sh.pendingStdin, sh.lastReadSrc
		sh.pendingStdin, sh.lastReadSrc = text, text
		out, code := sh.execRedirBody(n, cmd, value{nil, text, "text"})
		sh.pendingStdin, sh.lastReadSrc = savedPending, savedSrc
		return out, code
	}
	if target, ok := cmd.redirect["<"]; ok {
		if b, err := os.ReadFile(target); err == nil {
			in = value{nil, string(b), "text"}
			savedPending, savedSrc := sh.pendingStdin, sh.lastReadSrc
			sh.pendingStdin, sh.lastReadSrc = string(b), string(b)
			out, code := sh.execRedirBody(n, cmd, in)
			sh.pendingStdin, sh.lastReadSrc = savedPending, savedSrc
			return out, code
		}
	}
	return sh.execRedirBody(n, cmd, in)
}

// execRedirBody captures stdout when > or >> or >&2 applies,
// then writes the captured output to its destination.
func (sh *shell) execRedirBody(n *redirNode, cmd *command, in value) (value, int) {
	_, hasOut := cmd.redirect[">"]
	_, hasAppend := cmd.redirect[">>"]
	if !hasOut && !hasAppend && !cmd.stdoutToErr {
		// 2> still applies to compound bodies
		if target, ok := cmd.redirect["2>"]; ok {
			if f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644); err == nil {
				saved := sh.stderr
				sh.stderr = f
				out, code := n.body.exec(sh, in)
				sh.stderr = saved
				f.Close()
				return out, code
			}
		}
		return n.body.exec(sh, in)
	}
	var buf bytes.Buffer
	saved := sh.stdout
	sh.stdout = &buf
	out, code := n.body.exec(sh, in)
	sh.stdout = saved
	text := buf.String()
	if out.objects != nil {
		text = out.render()
		if buf.Len() > 0 && !strings.Contains(text, buf.String()) {
			text = buf.String()
		}
	}
	if target, ok := cmd.redirect[">"]; ok {
		os.WriteFile(target, []byte(text), 0o644)
		return value{nil, "", "text"}, code
	}
	if target, ok := cmd.redirect[">>"]; ok {
		if f, err := os.OpenFile(target, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.WriteString(text)
			f.Close()
		}
		return value{nil, "", "text"}, code
	}
	fmt.Fprint(sh.stderr, text)
	return value{nil, "", "text"}, code
}

func (sh *shell) applyRedirOut(redir map[string]string, out value, code int) (value, int) {
	if target, ok := redir[">"]; ok {
		expanded := sh.expandWord(target)
		if len(expanded) > 0 {
			os.WriteFile(expanded[0], []byte(out.render()), 0o644)
		}
		return value{nil, "", "text"}, code
	}
	if target, ok := redir[">>"]; ok {
		expanded := sh.expandWord(target)
		if len(expanded) > 0 {
			if f, err := os.OpenFile(expanded[0], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				f.WriteString(out.render())
				f.Close()
			}
		}
		return value{nil, "", "text"}, code
	}
	return out, code
}

// ---------- case/esac ----------

type caseArm struct {
	patterns []string
	body     node
}
type caseNode struct {
	word string
	arms []caseArm
}

func (n *caseNode) exec(sh *shell, in value) (value, int) {
	subject := sh.expandWordNoSplit(n.word)
	if sh.expandErr != "" {
		return value{nil, "", "text"}, sh.expansionFailure()
	}
	for _, arm := range n.arms {
		for _, pat := range arm.patterns {
			expanded := sh.expandWordPattern(pat)
			if sh.matchPattern(expanded, subject) {
				if arm.body == nil {
					return value{nil, "", "text"}, 0
				}
				return sh.execAndAfter(arm.body, in)
			}
		}
	}
	return value{nil, "", "text"}, 0
}

// ---------- trap ----------

func normalizeSignal(name string) (string, bool) {
	n := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(name), "SIG"))
	switch n {
	case "ERR":
		return "ERR", true
	case "DEBUG":
		return "DEBUG", true
	case "RETURN":
		return "RETURN", true
	case "EXIT", "0":
		return "EXIT", true
	case "INT", "2":
		return "INT", true
	case "TERM", "15":
		return "TERM", true
	case "HUP", "1":
		return "HUP", true
	case "QUIT", "3":
		return "QUIT", true
	case "USR1", "10":
		return "USR1", true
	case "USR2", "12":
		return "USR2", true
	case "PIPE", "13":
		return "PIPE", true
	case "ALRM", "14":
		return "ALRM", true
	case "CHLD", "17":
		return "CHLD", true
	case "CONT", "18":
		return "CONT", true
	case "TSTP", "20":
		return "TSTP", true
	case "WINCH", "28":
		return "WINCH", true
	}
	return "", false
}

func signalFor(name string) os.Signal {
	switch name {
	case "INT":
		return syscall.SIGINT
	case "TERM":
		return syscall.SIGTERM
	case "HUP":
		return syscall.SIGHUP
	case "QUIT":
		return syscall.SIGQUIT
	case "USR1":
		return syscall.SIGUSR1
	case "USR2":
		return syscall.SIGUSR2
	case "PIPE":
		return syscall.SIGPIPE
	case "ALRM":
		return syscall.SIGALRM
	case "CHLD":
		return syscall.SIGCHLD
	case "CONT":
		return syscall.SIGCONT
	case "TSTP":
		return syscall.SIGTSTP
	case "WINCH":
		return syscall.SIGWINCH
	}
	return nil
}

var (
	sigChan  chan os.Signal
	sigOnce  sync.Once
	sigShell *shell
	sigMu    sync.Mutex
)

// installSignalDispatch routes trapped signals to the current shell.
// only signals with a trap are Notify'd, so default behavior is
// untouched until a trap is set (interactive INT-ignore excepted).
func (sh *shell) installSignalDispatch(sig os.Signal) {
	sigMu.Lock()
	sigShell = sh
	sigMu.Unlock()
	sigOnce.Do(func() {
		sigChan = make(chan os.Signal, 8)
		go func() {
			for s := range sigChan {
				sigMu.Lock()
				target := sigShell
				sigMu.Unlock()
				if target != nil {
					target.handleSignal(s)
				}
			}
		}()
	})
	signal.Notify(sigChan, sig)
}

func (sh *shell) handleSignal(s os.Signal) {
	name := ""
	for _, cand := range []string{"INT", "TERM", "HUP", "QUIT", "USR1", "USR2", "PIPE", "ALRM", "CHLD", "CONT", "TSTP", "WINCH"} {
		if signalFor(cand) == s {
			name = cand
		}
	}
	sh.trapMu.Lock()
	cmd, ok := sh.traps[name]
	sh.trapMu.Unlock()
	if !ok || cmd == "" {
		return // ignored, or interactive INT shield
	}
	sub := *sh
	sub.runLine(cmd)
	if sub.exitFlag {
		code := sub.exitCode
		sh.runExitTrap()
		os.Exit(code)
	}
}

// trap builtin: trap [cmd sig...] | trap - sig... | trap ” sig... | trap (list)
func (sh *shell) trapBuiltin(args []string) (value, int) {
	sh.ensureInit()
	if len(args) == 1 && args[0] == "-l" {
		return value{nil, " 1) SIGHUP\t 2) SIGINT\t 3) SIGQUIT\t15) SIGTERM\n10) SIGUSR1\t12) SIGUSR2\t13) SIGPIPE\t14) SIGALRM\n", "text"}, 0
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "-p") {
		var names []string
		sh.trapMu.Lock()
		for n := range sh.traps {
			names = append(names, n)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "trap -- %s %s\n", shellQuote(sh.traps[n]), n)
		}
		sh.trapMu.Unlock()
		return value{nil, b.String(), "text"}, 0
	}
	if len(args) < 2 {
		fmt.Fprintln(sh.stderr, "trap: usage: trap [command] signal...")
		return value{nil, "", "text"}, 1
	}
	cmd, sigs := args[0], args[1:]
	for _, s := range sigs {
		name, ok := normalizeSignal(s)
		if !ok {
			fmt.Fprintf(sh.stderr, "trap: %s: invalid signal specification\n", s)
			return value{nil, "", "text"}, 1
		}
		sh.trapMu.Lock()
		if cmd == "-" {
			delete(sh.traps, name)
		} else {
			sh.traps[name] = cmd
		}
		sh.trapMu.Unlock()
		if sig := signalFor(name); sig != nil {
			if cmd == "-" && !sh.interactive {
				signal.Reset(sig)
			} else {
				sh.installSignalDispatch(sig)
			}
		}
	}
	return value{nil, "", "text"}, 0
}

// runExitTrap runs the EXIT trap once; returns exit code override or -1.
func (sh *shell) runExitTrap() int {
	sh.trapMu.Lock()
	cmd, ok := sh.traps["EXIT"]
	if ok {
		delete(sh.traps, "EXIT")
	}
	sh.trapMu.Unlock()
	if !ok || cmd == "" {
		return -1
	}
	savedFlag, savedCode := sh.exitFlag, sh.exitCode
	sh.exitFlag = false
	sh.runLine(cmd)
	if sh.exitFlag {
		return sh.exitCode
	}
	sh.exitFlag, sh.exitCode = savedFlag, savedCode
	return -1
}

// finish: run EXIT trap, resolve final process exit code.
func (sh *shell) finish(code int) int {
	if override := sh.runExitTrap(); override >= 0 {
		code = override
	}
	sh.sessionEndHook(code)
	return code
}

// ---------- job control ----------

type job struct {
	id   int
	cmd  string
	done chan struct{}
	mu   sync.Mutex
	proc *os.Process
	exit int
	// state: Running | Stopped | Done
	state    string
	notified bool
}

func (j *job) setProc(p *os.Process) {
	j.mu.Lock()
	j.proc = p
	j.mu.Unlock()
}
func (j *job) pid() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.proc != nil {
		return j.proc.Pid
	}
	return 0
}
func (j *job) getState() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state
}
func (j *job) setState(s string) {
	j.mu.Lock()
	if j.state != "Done" {
		j.state = s
	}
	j.mu.Unlock()
}

type jobTable struct {
	mu   sync.Mutex
	jobs map[int]*job
	next int
}

func (t *jobTable) add(cmd string) *job {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.jobs == nil {
		t.jobs = map[int]*job{}
	}
	id := 1
	for t.jobs[id] != nil {
		id++
	}
	t.next = id
	j := &job{id: id, cmd: cmd, done: make(chan struct{}), state: "Running"}
	t.jobs[j.id] = j
	return j
}
func (t *jobTable) get(id int) *job {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.jobs[id]
}
func (t *jobTable) remove(id int) {
	t.mu.Lock()
	delete(t.jobs, id)
	t.mu.Unlock()
}
func (t *jobTable) all() []*job {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*job
	for _, j := range t.jobs {
		out = append(out, j)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].id < out[k].id })
	return out
}
func (t *jobTable) latest() *job {
	all := t.all()
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

type bgNode struct {
	body node
	repr string
}

func nodeRepr(n node) string {
	switch v := n.(type) {
	case *simpleNode:
		s := strings.Join(v.words, " ")
		for op, target := range v.redir {
			s += " " + op + " " + target
		}
		if v.merge {
			s += " 2>&1"
		}
		return s
	case *pipeNode:
		parts := []string{}
		for _, s := range v.stages {
			parts = append(parts, nodeRepr(s))
		}
		return strings.Join(parts, " | ")
	case *negNode:
		return "! " + nodeRepr(v.body)
	case *andOrNode:
		s := nodeRepr(v.first)
		for _, r := range v.rest {
			s += " " + r.op + " " + nodeRepr(r.n)
		}
		return s
	case *listNode:
		parts := []string{}
		for _, s := range v.items {
			parts = append(parts, nodeRepr(s))
		}
		return strings.Join(parts, "; ")
	case *bgNode:
		return v.repr + " &"
	case *subshellNode:
		return "( " + nodeRepr(v.body) + " )"
	case *groupNode:
		return "{ " + nodeRepr(v.body) + "; }"
	case *redirNode:
		s := nodeRepr(v.body)
		for op, target := range v.redir {
			s += " " + op + " " + target
		}
		return s
	case *ifNode:
		s := "if " + nodeRepr(v.cond) + "; then " + nodeRepr(v.then)
		if v.els != nil {
			s += "; else " + nodeRepr(v.els)
		}
		return s + "; fi"
	case *forNode:
		return "for " + v.varName + " in " + strings.Join(v.words, " ") +
			"; do " + nodeRepr(v.body) + "; done"
	case *whileNode:
		kw := "while"
		if v.until {
			kw = "until"
		}
		return kw + " " + nodeRepr(v.cond) + "; do " + nodeRepr(v.body) + "; done"
	case *caseNode:
		var b strings.Builder
		b.WriteString("case " + v.word + " in ")
		for _, arm := range v.arms {
			b.WriteString(strings.Join(arm.patterns, "|") + ") " + nodeRepr(arm.body) + ";; ")
		}
		b.WriteString("esac")
		return b.String()
	case *funcDefNode:
		return v.name + "() " + nodeRepr(v.body)
	case *arithNode:
		return "(( " + v.expr + " ))"
	case *arithForNode:
		return "for (( " + v.header + " )); do " + nodeRepr(v.body) + "; done"
	default:
		return "command"
	}
}

func (n *bgNode) exec(sh *shell, in value) (value, int) {
	sh.ensureInit()
	j := sh.jobs.add(n.repr)
	sh.lastBgID = j.id
	sub := *sh
	vars := map[string]string{}
	for k, v := range sh.vars {
		vars[k] = v
	}
	sub.vars = vars
	sub.jobRef = j
	sub.exitFlag = false
	go func() {
		_, code := n.body.exec(&sub, in)
		j.mu.Lock()
		j.exit = code
		j.state = "Done"
		j.mu.Unlock()
		close(j.done)
	}()
	// wait for external proc registration so $! is a real pid
	// (simple external commands only; cap covers first-command
	// extension-host spawn)
	waitMs := 0
	if sn, ok := n.body.(*simpleNode); ok && len(sn.words) > 0 && !isBuiltin(sn.words[0]) {
		waitMs = 1000
	}
	for i := 0; i < waitMs && j.pid() == 0 && j.getState() == "Running"; i++ {
		select {
		case <-j.done:
		case <-timeAfterMs(1):
		}
	}
	if sh.interactive || sh.opts.monitor {
		fmt.Fprintf(sh.stderr, "[%d] %d\n", j.id, j.pid())
	}
	return value{nil, "", "text"}, 0
}

// resolveJobArg: %n, %%, %+ , bare n, or empty = latest.
func (sh *shell) resolveJobArg(arg string) *job {
	sh.ensureInit()
	if arg == "" || arg == "%%" || arg == "%+" {
		return sh.jobs.latest()
	}
	idStr := strings.TrimPrefix(arg, "%")
	if id, err := strconv.Atoi(idStr); err == nil {
		if j := sh.jobs.get(id); j != nil {
			return j
		}
		// bare pid
		for _, j := range sh.jobs.all() {
			if j.pid() == id {
				return j
			}
		}
	}
	return nil
}

func (sh *shell) jobsBuiltin(args []string) (value, int) {
	sh.ensureInit()
	long := false
	for _, a := range args {
		if a == "-l" {
			long = true
		}
	}
	var b strings.Builder
	for _, j := range sh.jobs.all() {
		state := j.getState()
		if long {
			fmt.Fprintf(&b, "[%d] %d %s %s &\n", j.id, j.pid(), state, j.cmd)
		} else {
			fmt.Fprintf(&b, "[%d] %s %s &\n", j.id, state, j.cmd)
		}
		if state == "Done" {
			sh.jobs.remove(j.id)
		}
	}
	return value{nil, b.String(), "text"}, 0
}

func (sh *shell) fgBuiltin(args []string) (value, int) {
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	j := sh.resolveJobArg(arg)
	if j == nil {
		fmt.Fprintln(sh.stderr, "fg: no such job")
		return value{nil, "", "text"}, 1
	}
	if sh.interactive || sh.opts.monitor {
		fmt.Fprintln(sh.stderr, j.cmd)
	}
	if j.getState() == "Stopped" {
		if p := j.pid(); p > 0 {
			syscall.Kill(p, syscall.SIGCONT)
		}
		j.setState("Running")
	}
	<-j.done
	sh.jobs.remove(j.id)
	j.mu.Lock()
	code := j.exit
	j.mu.Unlock()
	return value{nil, "", "text"}, code
}

func (sh *shell) bgBuiltin(args []string) (value, int) {
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	j := sh.resolveJobArg(arg)
	if j == nil {
		fmt.Fprintln(sh.stderr, "bg: no such job")
		return value{nil, "", "text"}, 1
	}
	if p := j.pid(); p > 0 {
		syscall.Kill(p, syscall.SIGCONT)
	}
	j.setState("Running")
	if sh.interactive || sh.opts.monitor {
		fmt.Fprintf(sh.stderr, "[%d] %s &\n", j.id, j.cmd)
	}
	return value{nil, "", "text"}, 0
}

func (sh *shell) waitBuiltin(args []string) (value, int) {
	sh.ensureInit()
	if len(args) == 0 {
		for _, j := range sh.jobs.all() {
			<-j.done
			sh.jobs.remove(j.id)
		}
		return value{nil, "", "text"}, 0
	}
	code := 0
	for _, arg := range args {
		j := sh.resolveJobArg(arg)
		if j == nil {
			fmt.Fprintf(sh.stderr, "wait: %s: no such job\n", arg)
			return value{nil, "", "text"}, 127
		}
		<-j.done
		sh.jobs.remove(j.id)
		j.mu.Lock()
		code = j.exit
		j.mu.Unlock()
	}
	return value{nil, "", "text"}, code
}

// kill builtin: kill [-sig] %n|pid... ; kill -l
func (sh *shell) killBuiltin(args []string) (value, int) {
	sig := syscall.SIGTERM
	var targets []string
	for _, a := range args {
		if a == "-l" {
			return value{nil, "HUP INT QUIT TERM KILL STOP CONT USR1 USR2\n", "text"}, 0
		}
		if strings.HasPrefix(a, "-") && len(targets) == 0 {
			name := strings.ToUpper(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "SIG"))
			switch name {
			case "TERM", "15":
				sig = syscall.SIGTERM
			case "KILL", "9":
				sig = syscall.SIGKILL
			case "INT", "2":
				sig = syscall.SIGINT
			case "HUP", "1":
				sig = syscall.SIGHUP
			case "QUIT", "3":
				sig = syscall.SIGQUIT
			case "STOP", "19":
				sig = syscall.SIGSTOP
			case "CONT", "18":
				sig = syscall.SIGCONT
			case "USR1", "10":
				sig = syscall.SIGUSR1
			case "USR2", "12":
				sig = syscall.SIGUSR2
			default:
				fmt.Fprintf(sh.stderr, "kill: %s: invalid signal\n", a)
				return value{nil, "", "text"}, 1
			}
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		fmt.Fprintln(sh.stderr, "kill: usage: kill [-signal] %job|pid...")
		return value{nil, "", "text"}, 1
	}
	code := 0
	for _, t := range targets {
		pid := 0
		var j *job
		if strings.HasPrefix(t, "%") {
			j = sh.resolveJobArg(t)
			if j == nil {
				fmt.Fprintf(sh.stderr, "kill: %s: no such job\n", t)
				code = 1
				continue
			}
			pid = j.pid()
		} else {
			pid, _ = strconv.Atoi(t)
			j = sh.resolveJobArg(t)
		}
		if pid <= 0 {
			fmt.Fprintf(sh.stderr, "kill: %s: no process (job not started or builtin)\n", t)
			code = 1
			continue
		}
		if err := syscall.Kill(pid, sig); err != nil {
			fmt.Fprintf(sh.stderr, "kill: %d: %v\n", pid, err)
			code = 1
			continue
		}
		if j != nil {
			if sig == syscall.SIGSTOP {
				j.setState("Stopped")
			}
			if sig == syscall.SIGCONT {
				j.setState("Running")
			}
		}
	}
	return value{nil, "", "text"}, code
}

// ---------- interactive prompt ----------

func isTTY(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// expandPS1: \w cwd (~ for home), \u user, \h hostname, \$ #/$, \n, \\.
func expandPS1(ps1 string) string {
	return expandPS1Shell(nil, ps1)
}

func expandPS1Shell(sh *shell, ps1 string) string {
	if ps1 == "" {
		if sh != nil {
			if v, ok := sh.vars["PS1"]; ok {
				ps1 = v
			}
		}
	}
	if ps1 == "" {
		ps1 = `casu\$ `
	}
	cwd := ""
	if sh != nil && sh.cwdLogical != "" {
		cwd = sh.cwdLogical
	} else {
		cwd, _ = os.Getwd()
	}
	home := os.Getenv("HOME")
	displayCwd := cwd
	if home != "" && (cwd == home || strings.HasPrefix(cwd, home+"/")) {
		displayCwd = "~" + strings.TrimPrefix(cwd, home)
	}
	user := os.Getenv("USER")
	if user == "" {
		user = "root"
	}
	host, _ := os.Hostname()
	if i := strings.IndexByte(host, '.'); i > 0 {
		host = host[:i]
	}
	dollar := "$"
	if os.Geteuid() == 0 {
		dollar = "#"
	}
	r := strings.NewReplacer(
		`\w`, displayCwd, `\W`, filepath.Base(cwd), `\u`, user, `\h`, host,
		`\H`, func() string { h, _ := os.Hostname(); return h }(),
		`\$`, dollar, `\n`, "\n", `\s`, "cash", `\\`, `\`,
	)
	out := r.Replace(ps1)
	// promptvars: $var and $(...) in PS1 expand (default on)
	if sh != nil && sh.shoptOn("promptvars") && strings.Contains(out, "$") {
		var b strings.Builder
		for i := 0; i < len(out); i++ {
			if out[i] == '$' && i+1 < len(out) {
				v, n := sh.expandDollar(out[i:])
				if n > 1 {
					b.WriteString(v)
					i += n - 1
					continue
				}
			}
			b.WriteByte(out[i])
		}
		out = b.String()
	}
	return out
}

// needsInput: incomplete construct -> read a continuation line.
func needsInput(src string) bool {
	return needsInputOpts(src, nil)
}

func needsInputOpts(src string, sh *shell) bool {
	trimmed := strings.TrimRight(src, " \t\n")
	if strings.HasSuffix(trimmed, "\\") && !strings.HasSuffix(trimmed, "\\\\") {
		// trailing backslash-newline continuation, unless the
		// backslash is inside single quotes (approx: quote scan
		// below would catch unterminated quote anyway)
		if !strings.Contains(trimmed, "'") {
			return true
		}
	}
	if _, _, err := extractHeredocs(src); err != nil && strings.Contains(err.Error(), "unterminated heredoc") {
		return true
	}
	inS, inD := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inS {
			if c == '\'' {
				inS = false
			}
			continue
		}
		if inD {
			if c == '\\' {
				i++
			} else if c == '"' {
				inD = false
			}
			continue
		}
		switch c {
		case '\'':
			inS = true
		case '"':
			inD = true
		case '\\':
			i++
		}
	}
	if inS || inD {
		return true
	}
	for _, op := range []string{"&&", "||", "|"} {
		if strings.HasSuffix(trimmed, op) {
			return true
		}
	}
	lo := lexOpts{comments: true, extglob: true}
	if sh != nil {
		lo = sh.lexOpts()
	}
	toks, err := rlexOpts(src, lo)
	if err != nil {
		return true
	}
	depth := map[string]int{}
	pairs := map[string]string{"if": "fi", "for": "done", "while": "done", "until": "done", "case": "esac"}
	closers := map[string]bool{"fi": true, "done": true, "esac": true}
	paren, brace := 0, 0
	for idx, t := range toks {
		if t.kind == "op" {
			switch t.val {
			case "(":
				paren++
			case ")":
				paren--
			}
			continue
		}
		// { } are words now; only standalone group braces count,
		// and only in command position (start, or after ;/then/do)
		if t.val == "{" || t.val == "}" {
			commandPos := idx == 0
			if idx > 0 {
				prev := toks[idx-1]
				commandPos = prev.val == ";" || prev.val == "then" ||
					prev.val == "do" || prev.val == "else" || prev.val == ")" ||
					prev.val == "&&" || prev.val == "||" || prev.val == "|"
			}
			if commandPos {
				if t.val == "{" {
					brace++
				} else {
					brace--
				}
			}
			continue
		}
		if _, ok := pairs[t.val]; ok {
			// only count keywords in command-ish position:
			// echo if / echo done must not unbalance
			commandPos := idx == 0
			if idx > 0 {
				prev := toks[idx-1]
				commandPos = prev.val == ";" || prev.val == "then" ||
					prev.val == "do" || prev.val == "else" ||
					prev.val == "&&" || prev.val == "||" || prev.val == "|" ||
					prev.val == "(" || prev.val == "{" || prev.val == "!"
			}
			if commandPos {
				depth[t.val]++
			}
		}
		if closers[t.val] {
			for open, close := range pairs {
				if close == t.val && depth[open] > 0 {
					depth[open]--
					break
				}
			}
		}
	}
	if paren > 0 || brace > 0 {
		return true
	}
	for _, d := range depth {
		if d > 0 {
			return true
		}
	}
	return false
}

// runInteractive: prompt (PS1/PS2) to promptOut (stderr in main, so
// stdout stays clean), basic line editing, continuation
// accumulation, ignoreeof (EOF needs IGNOREEOF consecutive hits,
// default 10). errexit/nounset do not exit the interactive loop.
// returns final exit code (pre EXIT trap).
func (sh *shell) runInteractive(in io.Reader, promptOut io.Writer) int {
	sh.setInteractive()
	sh.ensureInit()
	sh.maybeLaunchBanner()
	sh.maybeInteractiveBanner(promptOut)
	sh.installSignalDispatch(syscall.SIGINT)
	if sh.stdin == nil {
		sh.stdin = in
	}
	if sh.stdinBuf == nil {
		sh.stdinBuf = bufio.NewReader(in)
	}
	reader := sh.stdinBuf
	exit := 0
	var pending string
	eofCount := 0
	savedKind := sh.sourceKind
	sh.sourceKind = "interactive"
	defer func() { sh.sourceKind = savedKind }()
	for {
		if pending == "" {
			sh.notifyJobs()
			fmt.Fprint(promptOut, expandPS1Shell(sh, os.Getenv("PS1")))
		} else {
			ps2 := os.Getenv("PS2")
			if ps2 == "" {
				ps2 = "> "
			}
			fmt.Fprint(promptOut, ps2)
		}
		line, err := reader.ReadString('\n')
		if line == "" && err != nil {
			// EOF
			if sh.opts.ignoreeof {
				eofCount++
				limit := 10
				if v := sh.varGetRaw("IGNOREEOF"); v != "" {
					if n, err := strconv.Atoi(v); err == nil {
						limit = n
					}
				}
				if limit > 10 {
					limit = 10
				}
				if limit <= 0 {
					limit = 10
				}
				if eofCount < limit {
					fmt.Fprintln(promptOut, "Use \"exit\" to leave the shell.")
					continue
				}
			}
			break
		}
		eofCount = 0
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if pending == "" {
			pending = line
		} else {
			pending += "\n" + line
		}
		if needsInputOpts(pending, sh) {
			if err != nil {
				// EOF mid-construct: run what we have, parser
				// reports the syntax error
				src := pending
				pending = ""
				sh.inInteractiveLoop = true
				exit = sh.runLine(src)
				sh.inInteractiveLoop = false
				break
			}
			continue
		}
		src := pending
		pending = ""
		sh.maybeOrientPrompt(src)
		sh.inInteractiveLoop = true
		exit = sh.runLine(src)
		sh.inInteractiveLoop = false
		if sh.exitFlag {
			exit = sh.exitCode
			break
		}
		if err != nil {
			break
		}
	}
	if pending != "" {
		sh.inInteractiveLoop = true
		exit = sh.runLine(pending)
		sh.inInteractiveLoop = false
		if sh.exitFlag {
			exit = sh.exitCode
		}
	}
	return exit
}

func timeAfterMs(ms int) <-chan time.Time { return time.After(time.Duration(ms) * time.Millisecond) }
