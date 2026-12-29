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
	"path"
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
	body    node
	redir   map[string]string
	merge   bool
	heredoc *heredocSpec
}

func (n *redirNode) exec(sh *shell, in value) (value, int) {
	if n.heredoc != nil {
		text := sh.heredocText(n.heredoc)
		savedPending, savedSrc := sh.pendingStdin, sh.lastReadSrc
		sh.pendingStdin, sh.lastReadSrc = text, text
		out, code := n.body.exec(sh, value{nil, text, "text"})
		sh.pendingStdin, sh.lastReadSrc = savedPending, savedSrc
		return sh.applyRedirOut(n.redir, out, code)
	}
	if target, ok := n.redir["<"]; ok {
		expanded := sh.expandWord(target)
		if len(expanded) > 0 {
			if b, err := os.ReadFile(expanded[0]); err == nil {
				in = value{nil, string(b), "text"}
			}
		}
	}
	// capture stdout so > can redirect compound output
	if _, hasOut := n.redir[">"]; hasOut {
		var buf bytes.Buffer
		saved := sh.stdout
		sh.stdout = &buf
		out, code := n.body.exec(sh, in)
		sh.stdout = saved
		if out.objects == nil && buf.Len() > 0 {
			out = value{nil, buf.String(), "text"}
		}
		return sh.applyRedirOut(n.redir, out, code)
	}
	if _, hasAppend := n.redir[">>"]; hasAppend {
		var buf bytes.Buffer
		saved := sh.stdout
		sh.stdout = &buf
		out, code := n.body.exec(sh, in)
		sh.stdout = saved
		if out.objects == nil && buf.Len() > 0 {
			out = value{nil, buf.String(), "text"}
		}
		return sh.applyRedirOut(n.redir, out, code)
	}
	return n.body.exec(sh, in)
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
	subject := strings.Join(sh.expandWord(n.word), " ")
	for _, arm := range n.arms {
		for _, pat := range arm.patterns {
			expanded := strings.Join(sh.expandWord(pat), " ")
			if ok, _ := path.Match(expanded, subject); ok || expanded == subject {
				if arm.body == nil {
					return value{nil, "", "text"}, 0
				}
				return arm.body.exec(sh, in)
			}
		}
	}
	return value{nil, "", "text"}, 0
}

// ---------- trap ----------

func normalizeSignal(name string) (string, bool) {
	n := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(name), "SIG"))
	switch n {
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
	for _, cand := range []string{"INT", "TERM", "HUP", "QUIT", "USR1", "USR2"} {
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
	if len(args) == 0 {
		var names []string
		sh.trapMu.Lock()
		for n := range sh.traps {
			names = append(names, n)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "trap -- %q %s\n", sh.traps[n], n)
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
		return override
	}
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
	state string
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
		return strings.Join(v.words, " ")
	case *pipeNode:
		parts := []string{}
		for _, s := range v.stages {
			parts = append(parts, nodeRepr(s))
		}
		return strings.Join(parts, " | ")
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
		return v.repr
	case *subshellNode:
		return "( " + nodeRepr(v.body) + " )"
	case *groupNode:
		return "{ " + nodeRepr(v.body) + "; }"
	case *redirNode:
		return nodeRepr(v.body)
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
	if sh.interactive {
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
	if sh.interactive {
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
	if sh.interactive {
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
	if ps1 == "" {
		ps1 = `casu\$ `
	}
	cwd, _ := os.Getwd()
	home := os.Getenv("HOME")
	if home != "" && (cwd == home || strings.HasPrefix(cwd, home+"/")) {
		cwd = "~" + strings.TrimPrefix(cwd, home)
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
		`\w`, cwd, `\u`, user, `\h`, host, `\$`, dollar,
		`\n`, "\n", `\\`, `\`,
	)
	return r.Replace(ps1)
}

// needsInput: incomplete construct -> read a continuation line.
func needsInput(src string) bool {
	trimmed := strings.TrimRight(src, " \t")
	if strings.HasSuffix(trimmed, "\\") && !strings.HasSuffix(trimmed, "\\\\") {
		return true
	}
	// heredoc pending?
	if _, _, err := extractHeredocs(src); err != nil && strings.Contains(err.Error(), "unterminated heredoc") {
		return true
	}
	// unterminated quote / trailing operator / keyword balance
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
	// keyword/paren balance on words outside quotes (approx via rlex)
	toks, err := rlex(src)
	if err != nil {
		return true
	}
	depth := map[string]int{}
	pairs := map[string]string{"if": "fi", "for": "done", "while": "done", "until": "done", "case": "esac"}
	closers := map[string]bool{"fi": true, "done": true, "esac": true}
	paren, brace := 0, 0
	for _, t := range toks {
		if t.kind == "op" {
			switch t.val {
			case "(":
				paren++
			case ")":
				paren--
			case "{":
				brace++
			case "}":
				brace--
			}
			continue
		}
		if _, ok := pairs[t.val]; ok {
			depth[t.val]++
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
// stdout stays clean), basic line editing = stdin scanner +
// continuation accumulation. returns final exit code (pre EXIT trap).
func (sh *shell) runInteractive(in io.Reader, promptOut io.Writer) int {
	sh.interactive = true
	sh.ensureInit()
	// opt-in test flag: launch banner on stdout before the first
	// prompt (launch.go); default off, stdout stays clean
	sh.maybeLaunchBanner()
	// interactive shell survives ctrl-c; foreground children get it
	// via the tty process group. a user INT trap overrides.
	sh.installSignalDispatch(syscall.SIGINT)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	exit := 0
	var pending string
	for {
		if pending == "" {
			fmt.Fprint(promptOut, expandPS1(os.Getenv("PS1")))
		} else {
			ps2 := os.Getenv("PS2")
			if ps2 == "" {
				ps2 = "> "
			}
			fmt.Fprint(promptOut, ps2)
		}
		if !sc.Scan() {
			break
		}
		line := sc.Text()
		if pending == "" {
			pending = line
		} else {
			pending += "\n" + line
		}
		if needsInput(pending) {
			continue
		}
		src := pending
		pending = ""
		sh.maybeOrientPrompt(src)
		exit = sh.runLine(src)
		if sh.exitFlag {
			exit = sh.exitCode
			break
		}
	}
	if pending != "" {
		exit = sh.runLine(pending)
		if sh.exitFlag {
			exit = sh.exitCode
		}
	}
	return exit
}

func timeAfterMs(ms int) <-chan time.Time { return time.After(time.Duration(ms) * time.Millisecond) }
