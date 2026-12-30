package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// raw lexer: words keep quotes/$() for expansion at exec time.
type rtok struct{ kind, val string }

// lexOpts carries the parse-time option state: comments are
// stripped unless interactive-comments is off in an interactive
// shell; extglob groups stay inside words only when extglob is on
// at parse time (bash parses a whole line before executing it, so
// shopt -s extglob on the same line does not enable it there).
type lexOpts struct {
	comments bool
	extglob  bool
}

func (sh *shell) lexOpts() lexOpts {
	sh.ensureInit()
	comments := true
	if sh.interactive && !sh.opts.interactiveComments {
		comments = false
	}
	return lexOpts{comments: comments, extglob: sh.shoptOn("extglob")}
}

func rlex(s string) ([]rtok, error) {
	return rlexOpts(s, lexOpts{comments: true, extglob: true})
}

func rlexOpts(s string, lo lexOpts) ([]rtok, error) {
	var toks []rtok
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '\\' && i+1 < len(s) && s[i+1] == '\n' {
			i += 2 // line continuation
			continue
		}
		if c == '\n' || c == ';' {
			if strings.HasPrefix(s[i:], ";;&") {
				toks = append(toks, rtok{"op", ";;&"})
				i += 3
			} else if strings.HasPrefix(s[i:], ";;") {
				toks = append(toks, rtok{"op", ";;"})
				i += 2
			} else if strings.HasPrefix(s[i:], ";&") {
				toks = append(toks, rtok{"op", ";&"})
				i += 2
			} else {
				toks = append(toks, rtok{"op", ";"})
				i++
			}
			continue
		}
		if c == '#' && lo.comments {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		matched := false
		for _, op := range []string{"<<<", "&&", "||", "&>>", "&>", ">>", ">|", "2>&1", "2>>", "2>|", "2>", "1>&2", "1>>", "1>", ">&2", "|", ">", "<", "(", ")", "&"} {
			if strings.HasPrefix(s[i:], op) {
				toks = append(toks, rtok{"op", op})
				i += len(op)
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		start := i
		for i < len(s) {
			c = s[i]
			if c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '|' || c == '<' || c == '>' || c == '(' || c == ')' || c == '&' {
				// extglob group inside a word: @(...) ?(...) *(...)
				// +(...) !(...) — the ( belongs to the word
				if c == '(' && lo.extglob && i > start &&
					strings.ContainsRune("@?*+!", rune(s[i-1])) {
					depth := 0
					for i < len(s) {
						if s[i] == '\\' {
							i++
						} else if s[i] == '(' {
							depth++
						} else if s[i] == ')' {
							depth--
							if depth == 0 {
								i++
								break
							}
						}
						i++
					}
					continue
				}
				break
			}
			if c == '\'' {
				j := strings.IndexByte(s[i+1:], '\'')
				if j < 0 {
					return nil, fmt.Errorf("unterminated single quote")
				}
				i += j + 2
				continue
			}
			if c == '"' {
				i++
				for i < len(s) && s[i] != '"' {
					if s[i] == '\\' {
						i++
					}
					i++
				}
				if i >= len(s) {
					return nil, fmt.Errorf("unterminated double quote")
				}
				i++
				continue
			}
			if c == '$' && i+1 < len(s) && s[i+1] == '(' {
				depth := 0
				for i < len(s) {
					if s[i] == '(' {
						depth++
					}
					if s[i] == ')' {
						depth--
						if depth == 0 {
							i++
							break
						}
					}
					i++
				}
				continue
			}
			if c == '$' && i+1 < len(s) && s[i+1] == '{' {
				depth := 0
				for i < len(s) {
					if s[i] == '{' {
						depth++
					}
					if s[i] == '}' {
						depth--
						if depth == 0 {
							i++
							break
						}
					}
					i++
				}
				continue
			}
			if c == '`' {
				j := strings.IndexByte(s[i+1:], '`')
				if j < 0 {
					return nil, fmt.Errorf("unterminated backquote")
				}
				i += j + 2
				continue
			}
			if c == '\\' && i+1 < len(s) {
				if s[i+1] == '\n' {
					i += 2
					continue
				}
				i++
			}
			i++
		}
		if i == start {
			// a lone metacharacter the op table missed; emit it
			// as a word so the parser errors on it by name
			i++
		}
		toks = append(toks, rtok{"word", s[start:i]})
	}
	return toks, nil
}

type node interface {
	exec(sh *shell, in value) (value, int)
}
type listNode struct{ items []node }
type andOrNode struct {
	first node
	rest  []struct {
		op string
		n  node
	}
}
type pipeNode struct{ stages []node }
type negNode struct{ body node }
type simpleNode struct {
	words       []string
	redir       map[string]string
	merge       bool // 2>&1
	clobber     bool // >| overrides noclobber
	stdoutToErr bool // >&2
	heredoc     *heredocSpec
	herestring  string
	hasHerestr  bool
}
type ifNode struct {
	cond, then, els node
}
type forNode struct {
	varName string
	words   []string
	body    node
}
type whileNode struct {
	cond, body node
	until      bool
}
type funcDefNode struct {
	name string
	body node
}
type subshellNode struct{ body node }
type groupNode struct{ body node }
type arithNode struct{ expr string }

type parser struct {
	toks     []rtok
	pos      int
	heredocs []heredocSpec
	sh       *shell // for alias expansion at parse time; may be nil
	err      error
}

func (p *parser) fail(format string, args ...any) {
	if p.err == nil {
		p.err = fmt.Errorf(format, args...)
	}
}

// expectWord consumes a required keyword or records a syntax
// error (missing fi/done/esac must fail -n, not parse leniently)
func (p *parser) expectWord(w string) {
	if p.isWord(w) {
		p.next()
		return
	}
	p.fail("syntax error: expected %q", w)
}

func (p *parser) peek() (rtok, bool) {
	if p.pos < len(p.toks) {
		return p.toks[p.pos], true
	}
	return rtok{}, false
}
func (p *parser) next() rtok { t := p.toks[p.pos]; p.pos++; return t }
func (p *parser) isWord(w string) bool {
	t, ok := p.peek()
	return ok && t.kind == "word" && t.val == w
}
func (p *parser) isOp(o string) bool {
	t, ok := p.peek()
	return ok && t.kind == "op" && t.val == o
}
func (p *parser) skipSemis() {
	for p.isOp(";") {
		p.next()
	}
}

func parseProgram(s string) (node, error) {
	return parseProgramOpts(s, nil)
}

// parseProgramOpts parses with the shell's current parse-time
// state (comments, extglob, aliases). alias expansion happens
// here, in command position, when expand_aliases is on or the
// shell is interactive — bash semantics, including the rule that
// an alias defined on the same line does not expand there (the
// whole chunk is parsed before any of it executes).
func parseProgramOpts(s string, sh *shell) (node, error) {
	clean, heredocs, err := extractHeredocs(s)
	if err != nil {
		return nil, err
	}
	lo := lexOpts{comments: true, extglob: true}
	if sh != nil {
		lo = sh.lexOpts()
	}
	toks, err := rlexOpts(clean, lo)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks, heredocs: heredocs, sh: sh}
	n := p.parseList(nil)
	if p.err != nil {
		return nil, p.err
	}
	if p.pos < len(p.toks) {
		return nil, fmt.Errorf("syntax error near unexpected token %q", p.toks[p.pos].val)
	}
	return n, nil
}

func (p *parser) parseList(stopWords map[string]bool) node {
	var items []node
	p.skipSemis()
	for {
		t, ok := p.peek()
		if !ok || (t.kind == "op" && (t.val == ")" || t.val == ";;" || t.val == ";&" || t.val == ";;&")) {
			break
		}
		if t.kind == "word" && stopWords[t.val] {
			break
		}
		items = append(items, p.parseAndOr())
		p.skipSemis()
	}
	if len(items) == 1 {
		return items[0]
	}
	return &listNode{items}
}

func (p *parser) parseAndOr() node {
	n := &andOrNode{first: p.parsePipeline()}
	for p.isOp("&&") || p.isOp("||") {
		op := p.next().val
		p.skipSemis()
		n.rest = append(n.rest, struct {
			op string
			n  node
		}{op, p.parsePipeline()})
	}
	var result node = n
	if len(n.rest) == 0 {
		result = n.first
	}
	if p.isOp("&") {
		p.next()
		return &bgNode{body: result, repr: nodeRepr(result)}
	}
	return result
}

func (p *parser) parsePipeline() node {
	negate := false
	for p.isWord("!") {
		p.next()
		negate = !negate
		p.skipSemis()
	}
	stages := []node{p.parseCommand()}
	for p.isOp("|") {
		p.next()
		p.skipSemis()
		stages = append(stages, p.parseCommand())
	}
	var n node
	if len(stages) == 1 {
		n = stages[0]
	} else {
		n = &pipeNode{stages}
	}
	if negate {
		return &negNode{body: n}
	}
	return n
}

// parseCommand: primary plus trailing redirects on compound commands
// (while ... done <<EOF, { ...; } >file). simple commands handle
// their own redirects in parsePrimary.
func (p *parser) parseCommand() node {
	n := p.parsePrimary()
	if _, isSimple := n.(*simpleNode); isSimple {
		return n
	}
	rn := &redirNode{body: n, redir: map[string]string{}}
	for {
		t, ok := p.peek()
		if !ok || t.kind != "op" {
			break
		}
		switch t.val {
		case ">", ">>", "<", "2>", "2>>", "&>", "&>>", ">|", "1>", "1>>", "<<<":
			op := p.next().val
			p.applyRedirOp(rn, op)
		case "2>&1":
			p.next()
			rn.merge = true
		case ">&2", "1>&2":
			p.next()
			rn.stdoutToErr = true
		default:
			goto done
		}
	}
done:
	if len(rn.redir) == 0 && rn.heredoc == nil && !rn.merge && !rn.stdoutToErr && !rn.hasHerestr {
		return n
	}
	return rn
}

// applyRedirOp consumes the target word for a redirect operator
// into a redirNode (compound commands).
func (p *parser) applyRedirOp(rn *redirNode, op string) {
	switch op {
	case "&>":
		op, rn.merge = ">", true
	case "&>>":
		op, rn.merge = ">>", true
	case ">|":
		op, rn.clobber = ">", true
	case "1>":
		op = ">"
	case "1>>":
		op = ">>"
	}
	if _, ok := p.peek(); !ok {
		return
	}
	target := p.next().val
	if op == "<<<" {
		rn.herestring = target
		rn.hasHerestr = true
		return
	}
	if idx, isHD := heredocIndex(target); isHD && idx < len(p.heredocs) {
		spec := p.heredocs[idx]
		rn.heredoc = &spec
	} else {
		rn.redir[op] = target
	}
}

func (p *parser) parsePrimary() node {
	// alias expansion in command position (parse time)
	if p.sh != nil {
		p.expandAlias()
	}
	// function definition: name ( ) body, or function name [()] body
	if p.isWord("function") && p.pos+1 < len(p.toks) && p.toks[p.pos+1].kind == "word" {
		p.next()
		name := p.next().val
		if p.isOp("(") {
			p.next()
			if p.isOp(")") {
				p.next()
			}
		}
		p.skipSemis()
		return &funcDefNode{name, p.parseCommand()}
	}
	if t, ok := p.peek(); ok && t.kind == "word" && validName(t.val) &&
		p.pos+2 < len(p.toks) && p.toks[p.pos+1].val == "(" && p.toks[p.pos+2].val == ")" {
		name := p.next().val
		p.next()
		p.next()
		p.skipSemis()
		return &funcDefNode{name, p.parseCommand()}
	}
	// arithmetic command (( expr ))
	if p.isOp("(") && p.pos+1 < len(p.toks) && p.toks[p.pos+1].val == "(" {
		p.next()
		p.next()
		var parts []string
		depth := 2
		for {
			t, ok := p.peek()
			if !ok {
				break
			}
			p.next()
			if t.val == "(" {
				depth++
			}
			if t.val == ")" {
				depth--
				if depth == 0 {
					break
				}
				if depth == 1 {
					continue // inner close of ((...)); wait for outer
				}
			}
			if depth >= 2 || (depth == 1 && t.val != ")") {
				parts = append(parts, t.val)
			}
		}
		return &arithNode{expr: strings.Join(parts, " ")}
	}
	if p.isWord("case") {
		p.next()
		word := ""
		if _, ok := p.peek(); ok {
			word = p.next().val
		}
		p.skipSemis()
		if p.isWord("in") {
			p.next()
		}
		p.skipSemis()
		cn := &caseNode{word: word}
		for !p.isWord("esac") {
			if _, ok := p.peek(); !ok {
				break
			}
			if p.isOp("(") {
				p.next()
			}
			var patterns []string
			for {
				if t, ok := p.peek(); ok && t.kind == "word" {
					patterns = append(patterns, p.next().val)
				}
				if p.isOp("|") {
					p.next()
					continue
				}
				break
			}
			if p.isOp(")") {
				p.next()
			}
			body := p.parseList(map[string]bool{"esac": true})
			cn.arms = append(cn.arms, caseArm{patterns, body})
			if p.isOp(";;") || p.isOp(";&") || p.isOp(";;&") {
				p.next()
			}
			p.skipSemis()
		}
		p.expectWord("esac")
		return cn
	}
	if p.isWord("if") {
		p.next()
		cond := p.parseList(map[string]bool{"then": true})
		p.expectWord("then")
		then := p.parseList(map[string]bool{"else": true, "elif": true, "fi": true})
		var els node
		if p.isWord("elif") {
			p.toks[p.pos].val = "if"
			els = p.parseCommand()
			return &ifNode{cond, then, els}
		}
		if p.isWord("else") {
			p.next()
			els = p.parseList(map[string]bool{"fi": true})
		}
		p.expectWord("fi")
		return &ifNode{cond, then, els}
	}
	if p.isWord("for") {
		p.next()
		// for ((init; cond; step)) — desugar to while via arith
		if p.isOp("(") && p.pos+1 < len(p.toks) && p.toks[p.pos+1].val == "(" {
			p.next()
			p.next()
			var parts []string
			depth := 2
			for {
				t, ok := p.peek()
				if !ok {
					break
				}
				p.next()
				if t.val == "(" {
					depth++
				}
				if t.val == ")" {
					depth--
					if depth == 0 {
						break
					}
					continue
				}
				parts = append(parts, t.val)
			}
			p.skipSemis()
			p.expectWord("do")
			body := p.parseList(map[string]bool{"done": true})
			p.expectWord("done")
			return &arithForNode{header: strings.Join(parts, " "), body: body}
		}
		name := ""
		if _, ok := p.peek(); ok {
			name = p.next().val
		}
		var words []string
		if p.isWord("in") {
			p.next()
			for {
				t, ok := p.peek()
				if !ok || (t.kind == "op" && t.val == ";") || p.isWord("do") {
					break
				}
				words = append(words, p.next().val)
			}
		}
		p.skipSemis()
		p.expectWord("do")
		body := p.parseList(map[string]bool{"done": true})
		p.expectWord("done")
		return &forNode{name, words, body}
	}
	if p.isWord("while") || p.isWord("until") {
		until := p.next().val == "until"
		cond := p.parseList(map[string]bool{"do": true})
		p.expectWord("do")
		body := p.parseList(map[string]bool{"done": true})
		p.expectWord("done")
		return &whileNode{cond, body, until}
	}
	if p.isOp("(") {
		p.next()
		body := p.parseList(nil)
		if p.isOp(")") {
			p.next()
		} else {
			p.fail("syntax error: expected %q", ")")
		}
		return &subshellNode{body}
	}
	if p.isWord("{") {
		p.next()
		body := p.parseList(map[string]bool{"}": true})
		p.expectWord("}")
		return &groupNode{body}
	}
	sn := &simpleNode{redir: map[string]string{}}
	for {
		t, ok := p.peek()
		if !ok {
			break
		}
		if t.kind == "word" {
			sn.words = append(sn.words, p.next().val)
			continue
		}
		switch t.val {
		case ">", ">>", "<", "2>", "2>>", "&>", "&>>", ">|", "2>|", "1>", "1>>", "<<<":
			op := p.next().val
			switch op {
			case "&>":
				op, sn.merge = ">", true
			case "&>>":
				op, sn.merge = ">>", true
			case ">|":
				op, sn.clobber = ">", true
			case "2>|":
				op = "2>"
			case "1>":
				op = ">"
			case "1>>":
				op = ">>"
			}
			if _, ok := p.peek(); ok {
				target := p.next().val
				if op == "<<<" {
					sn.herestring = target
					sn.hasHerestr = true
				} else if idx, isHD := heredocIndex(target); isHD && idx < len(p.heredocs) {
					spec := p.heredocs[idx]
					sn.heredoc = &spec
				} else {
					sn.redir[op] = target
				}
			}
		case "2>&1":
			p.next()
			sn.merge = true
		case ">&2", "1>&2":
			p.next()
			sn.stdoutToErr = true
		default:
			return sn
		}
	}
	return sn
}

// expandAlias replaces an alias word in command position with
// its value's tokens, recursively, with bash's trailing-space
// rule (value ending in space: next word is alias-checked too).
// an alias whose value starts with itself does not loop.
func (p *parser) expandAlias() {
	sh := p.sh
	if sh == nil || (!sh.interactive && !sh.shoptOn("expand_aliases")) {
		return
	}
	seen := map[string]bool{}
	for {
		t, ok := p.peek()
		if !ok || t.kind != "word" || seen[t.val] {
			return
		}
		val, isAlias := sh.aliases[t.val]
		if !isAlias {
			return
		}
		seen[t.val] = true
		toks, err := rlexOpts(val, sh.lexOpts())
		if err != nil || len(toks) == 0 {
			return
		}
		trailingSpace := strings.HasSuffix(val, " ") || strings.HasSuffix(val, "\t")
		rest := append([]rtok(nil), p.toks[p.pos+1:]...)
		p.toks = append(append(append([]rtok(nil), p.toks[:p.pos]...), toks...), rest...)
		if !trailingSpace {
			// first word of the expansion may itself be an alias
			continue
		}
		// trailing space: alias-check the word after the expansion
		saved := p.pos
		p.pos += len(toks)
		p.expandAlias()
		p.pos = saved
		return
	}
}

type arithForNode struct {
	header string
	body   node
}

// ---------- expansion ----------

// varGetRaw returns a variable's value with no nounset check.
func (sh *shell) varGetRaw(name string) string {
	sh.ensureInit()
	switch name {
	case "?":
		return strconv.Itoa(sh.lastExit)
	case "$":
		return strconv.Itoa(os.Getpid())
	case "!":
		if j := sh.jobs.get(sh.lastBgID); j != nil && j.pid() > 0 {
			return strconv.Itoa(j.pid())
		}
		if sh.lastBgID > 0 {
			return strconv.Itoa(sh.lastBgID)
		}
		return ""
	case "0":
		if sh.zero != "" {
			return sh.zero
		}
		return "casu-shell"
	case "#":
		return strconv.Itoa(len(sh.positional))
	case "@", "*":
		return strings.Join(sh.positional, " ")
	case "-":
		return sh.flagString()
	case "PIPESTATUS":
		parts := make([]string, len(sh.pipeStatus))
		for i, c := range sh.pipeStatus {
			parts[i] = strconv.Itoa(c)
		}
		return strings.Join(parts, " ")
	case "SHELLOPTS":
		return sh.shellOptsVar()
	case "BASHOPTS":
		return sh.bashOptsVar()
	case "PWD":
		if sh.cwdLogical != "" {
			return sh.cwdLogical
		}
	case "RANDOM":
		return strconv.Itoa(int(time.Now().UnixNano() % 32768))
	case "LINENO":
		return strconv.Itoa(sh.lineno)
	case "SECONDS":
		return strconv.Itoa(int(time.Since(sh.startTime).Seconds()))
	case "UID":
		return strconv.Itoa(os.Getuid())
	case "EUID":
		return strconv.Itoa(os.Geteuid())
	case "PPID":
		return strconv.Itoa(os.Getppid())
	case "HOSTNAME":
		h, _ := os.Hostname()
		return h
	case "BASH_VERSION":
		// honesty over impersonation: cash is not bash 5.2
		return "cash (casu-shell) slice3"
	case "IFS":
		if v, ok := sh.vars["IFS"]; ok {
			return v
		}
		if v, ok := os.LookupEnv("IFS"); ok {
			return v
		}
		return " \t\n"
	}
	if n, err := strconv.Atoi(name); err == nil && n >= 1 {
		if n <= len(sh.positional) {
			return sh.positional[n-1]
		}
		return ""
	}
	if v, ok := sh.vars[name]; ok {
		return v
	}
	return os.Getenv(name)
}

// varIsset reports whether a variable is set (empty counts).
func (sh *shell) varIsset(name string) bool {
	sh.ensureInit()
	switch name {
	case "?", "$", "!", "0", "#", "@", "*", "-", "PIPESTATUS",
		"SHELLOPTS", "BASHOPTS", "PWD", "RANDOM", "LINENO",
		"SECONDS", "UID", "EUID", "PPID", "HOSTNAME", "BASH_VERSION", "IFS":
		return true
	}
	if n, err := strconv.Atoi(name); err == nil && n >= 1 {
		return n <= len(sh.positional)
	}
	if _, ok := sh.vars[name]; ok {
		return true
	}
	_, ok := os.LookupEnv(name)
	return ok
}

// varGet is varGetRaw plus nounset: expanding an unset variable
// under -u records a fatal expansion error (the command does not
// run; non-interactive shells exit). ${var:-} forms never reach
// here unset — expandDollar checks isset first for those.
func (sh *shell) varGet(name string) string {
	if sh.opts.nounset && !sh.varIsset(name) {
		sh.expandError(fmt.Sprintf("%s: unbound variable", name), true)
		return ""
	}
	return sh.varGetRaw(name)
}

// expandError records the first expansion error of a command.
// fatal (nounset, ${var:?}) exits a non-interactive shell with
// 127 from -c, 1 from script/stdin (bash); in the interactive
// loop it only aborts the command.
func (sh *shell) expandError(msg string, fatal bool) {
	if sh.expandErr != "" {
		return
	}
	sh.expandErr = msg
	sh.expandFatal = fatal
}

// setVar assigns a shell variable honoring readonly, allexport,
// and pre-existing export attribute. returns false if readonly.
func (sh *shell) setVar(name, val string) bool {
	sh.ensureInit()
	if sh.readonlyVars[name] || name == "SHELLOPTS" || name == "BASHOPTS" ||
		name == "PIPESTATUS" || name == "UID" || name == "EUID" || name == "PPID" {
		sh.expandError(fmt.Sprintf("%s: readonly variable", name), false)
		return false
	}
	sh.vars[name] = val
	if name == "PWD" {
		sh.cwdLogical = val
	}
	if sh.opts.allexport || sh.exported[name] {
		sh.exported[name] = true
		os.Setenv(name, val)
	} else if _, inEnv := os.LookupEnv(name); inEnv {
		// reassigning an inherited exported var keeps it exported
		sh.exported[name] = true
		os.Setenv(name, val)
	}
	return true
}

func (sh *shell) unsetVar(name string) {
	sh.ensureInit()
	delete(sh.vars, name)
	if sh.exported[name] {
		delete(sh.exported, name)
		os.Unsetenv(name)
	}
}

// expandWord expands one raw word to fields: brace expansion,
// tilde, parameter/command/arithmetic, word splitting on IFS for
// unquoted expansions, pathname expansion. quoted parts never
// split or glob. "$@" yields one field per positional.
func (sh *shell) expandWord(raw string) []string {
	return sh.expandWordMode(raw, true, true)
}

// expandWordNoSplit: assignment values, case subjects, redirect
// targets — no splitting, no glob.
func (sh *shell) expandWordNoSplit(raw string) string {
	fields := sh.expandWordMode(raw, false, false)
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

func (sh *shell) expandWordMode(raw string, split, glob bool) []string {
	sh.ensureInit()
	variants := []string{raw}
	if sh.opts.braceexpand {
		variants = braceExpand(raw)
	}
	var out []string
	for _, variant := range variants {
		for _, f := range sh.expandVariant(variant, split) {
			if glob {
				words, failed := sh.globExpand(f)
				if failed {
					sh.expandError(fmt.Sprintf("no match: %s", f.text), true) // failglob exits non-interactive shells, code 1
					sh.expandFailglob = true
					continue
				}
				out = append(out, words...)
			} else {
				out = append(out, f.text)
			}
		}
	}
	return out
}

// fieldBuilder accumulates one word's fields with glob tracking.
type fieldBuilder struct {
	fields  []globField
	cur     strings.Builder
	pattern strings.Builder
	glob    bool
	present bool // current field exists (quoted empty counts)
}

func (fb *fieldBuilder) flush() {
	if fb.present {
		fb.fields = append(fb.fields, globField{fb.cur.String(), fb.pattern.String(), fb.glob})
	}
	fb.cur.Reset()
	fb.pattern.Reset()
	fb.glob = false
	fb.present = false
}

// literal appends unquoted literal text; glob metachars in it
// mark the field as a pathname pattern.
func (fb *fieldBuilder) literal(s string, extglob bool) {
	fb.present = true
	fb.cur.WriteString(s)
	fb.pattern.WriteString(s)
	if hasGlobMeta(s, extglob) {
		fb.glob = true
	}
}

// quoted appends quoted/escaped text: no splitting, glob chars
// escaped in the pattern so they match literally.
func (fb *fieldBuilder) quoted(s string) {
	fb.present = true
	fb.cur.WriteString(s)
	for _, r := range s {
		if strings.ContainsRune(`*?[]\@+!()|`, r) {
			fb.pattern.WriteByte('\\')
		}
		fb.pattern.WriteRune(r)
	}
}

// expansion appends an unquoted expansion result with IFS word
// splitting. glob metachars from expansions do pathname-expand
// in bash, so they mark the field too.
func (fb *fieldBuilder) expansion(s string, ifs string, split bool, extglob bool) {
	if !split {
		fb.present = true
		fb.cur.WriteString(s)
		fb.pattern.WriteString(s)
		if hasGlobMeta(s, extglob) {
			fb.glob = true
		}
		return
	}
	// split on IFS whitespace (space/tab/newline in IFS) with
	// runs collapsing; other IFS chars delimit single fields
	i := 0
	for i < len(s) {
		c := s[i]
		if strings.IndexByte(ifs, c) >= 0 {
			if c == ' ' || c == '\t' || c == '\n' {
				// whitespace delimiter: end field if present,
				// skip the run
				fb.flush()
				for i < len(s) && strings.IndexByte(ifs, s[i]) >= 0 &&
					(s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
					i++
				}
				continue
			}
			fb.flush()
			i++
			// whitespace after a non-whitespace delimiter is eaten
			for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') &&
				strings.IndexByte(ifs, s[i]) >= 0 {
				i++
			}
			continue
		}
		start := i
		for i < len(s) && strings.IndexByte(ifs, s[i]) < 0 {
			i++
		}
		fb.literal(s[start:i], extglob)
	}
}

func (sh *shell) expandVariant(raw string, split bool) []globField {
	fb := &fieldBuilder{}
	extglob := sh.shoptOn("extglob")
	ifs := sh.varGetRaw("IFS")
	i := 0
	// tilde expansion at word start (and after : in assignments,
	// handled by caller passing the value; here: ~, ~/, ~+, ~-,
	// ~user)
	if strings.HasPrefix(raw, "~") {
		rest := raw[1:]
		end := strings.IndexByte(rest, '/')
		var name, tail string
		if end < 0 {
			name, tail = rest, ""
		} else {
			name, tail = rest[:end], rest[end:]
		}
		home := ""
		switch name {
		case "":
			home = os.Getenv("HOME")
		case "+":
			home = sh.varGetRaw("PWD")
		case "-":
			home = sh.varGetRaw("OLDPWD")
		default:
			if u, err := lookupUserHome(name); err == nil {
				home = u
			}
		}
		if home != "" {
			fb.quoted(home)
			raw = tail
			i = 0
		}
	}
	for i < len(raw) {
		c := raw[i]
		switch {
		case c == '\'':
			j := strings.IndexByte(raw[i+1:], '\'')
			if j < 0 {
				fb.quoted(raw[i+1:])
				i = len(raw)
			} else {
				fb.quoted(raw[i+1 : i+1+j])
				i += j + 2
			}
		case c == '"' || (c == '$' && i+1 < len(raw) && raw[i+1] == '"'):
			// double quotes and $"..." locale strings
			if c == '$' {
				i++
			}
			i++
			fb.present = true
			for i < len(raw) && raw[i] != '"' {
				switch {
				case raw[i] == '\\' && i+1 < len(raw) &&
					strings.ContainsRune(`$`+"`"+`"\\`+"\n", rune(raw[i+1])):
					if raw[i+1] != '\n' {
						fb.quoted(string(raw[i+1]))
					}
					i += 2
				case raw[i] == '$':
					vals, n := sh.expandDollarFields(raw[i:], true)
					for vi, v := range vals {
						if vi > 0 {
							fb.flush()
							fb.present = true
						}
						fb.quoted(v)
					}
					i += n
				case raw[i] == '`':
					j := strings.IndexByte(raw[i+1:], '`')
					if j < 0 {
						fb.quoted(raw[i:])
						i = len(raw)
					} else {
						fb.quoted(sh.subst(raw[i+1 : i+1+j]))
						i += j + 2
					}
				default:
					fb.quoted(string(raw[i]))
					i++
				}
			}
			i++ // closing quote
		case c == '$' && i+1 < len(raw) && raw[i+1] == '\'':
			// $'...' ANSI-C quoting
			j := i + 2
			var b strings.Builder
			for j < len(raw) && raw[j] != '\'' {
				if raw[j] == '\\' && j+1 < len(raw) {
					b.WriteString(ansiEscape(raw[j+1:]))
					j += 1 + ansiEscapeLen(raw[j+1:])
				} else {
					b.WriteByte(raw[j])
					j++
				}
			}
			fb.quoted(b.String())
			i = j + 1
		case c == '$':
			vals, n := sh.expandDollarFields(raw[i:], false)
			for vi, v := range vals {
				if vi > 0 {
					// "$@"-style multi-field even unquoted:
					// each positional splits separately
					fb.flush()
				}
				fb.expansion(v, ifs, split, extglob)
			}
			i += n
		case c == '`':
			j := strings.IndexByte(raw[i+1:], '`')
			if j < 0 {
				fb.expansion(raw[i:], ifs, split, extglob)
				i = len(raw)
			} else {
				fb.expansion(sh.subst(raw[i+1:i+1+j]), ifs, split, extglob)
				i += j + 2
			}
		case c == '\\' && i+1 < len(raw):
			if raw[i+1] == '\n' {
				i += 2
			} else {
				fb.quoted(string(raw[i+1]))
				i += 2
			}
		default:
			// literal run up to the next special char
			start := i
			for i < len(raw) && !strings.ContainsRune(`'"$`+"`"+`\\`, rune(raw[i])) {
				i++
			}
			if i == start {
				i++
			}
			fb.literal(raw[start:i], extglob)
		}
	}
	fb.flush()
	return fb.fields
}

func ansiEscape(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case 'n':
		return "\n"
	case 't':
		return "\t"
	case 'r':
		return "\r"
	case 'a':
		return "\a"
	case 'b':
		return "\b"
	case 'f':
		return "\f"
	case 'v':
		return "\v"
	case 'e', 'E':
		return "\x1b"
	case '\\':
		return "\\"
	case '\'':
		return "'"
	case '"':
		return "\""
	case '?':
		return "?"
	case 'x':
		if len(s) >= 3 {
			if n, err := strconv.ParseInt(s[1:3], 16, 32); err == nil {
				return string(rune(n))
			}
		}
		if len(s) >= 2 {
			if n, err := strconv.ParseInt(s[1:2], 16, 32); err == nil {
				return string(rune(n))
			}
		}
		return "x"
	default:
		return string(s[0])
	}
}
func ansiEscapeLen(s string) int {
	if len(s) > 0 && s[0] == 'x' {
		n := 1
		for n < len(s) && n <= 2 && isHex(s[n]) {
			n++
		}
		return n
	}
	return 1
}
func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func lookupUserHome(name string) (string, error) {
	b, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 6 && fields[0] == name {
			return fields[5], nil
		}
	}
	return "", fmt.Errorf("no such user %s", name)
}

// expandDollarFields expands one $-form. quoted=true inside
// double quotes ("$@" keeps positionals as separate fields,
// "$*" joins with first IFS char). returns fields + bytes used.
func (sh *shell) expandDollarFields(s string, quoted bool) ([]string, int) {
	// arithmetic $((...))
	if strings.HasPrefix(s, "$((") {
		j := strings.Index(s, "))")
		if j < 0 {
			return []string{s}, len(s)
		}
		return []string{strconv.Itoa(sh.arith(s[3:j]))}, j + 2
	}
	// command substitution $(...)
	if strings.HasPrefix(s, "$(") {
		depth := 0
		j := 0
		for j < len(s) {
			if s[j] == '(' {
				depth++
			}
			if s[j] == ')' {
				depth--
				if depth == 0 {
					break
				}
			}
			j++
		}
		if j >= len(s) {
			return []string{s}, len(s)
		}
		return []string{sh.subst(s[2:j])}, j + 1
	}
	if strings.HasPrefix(s, "${") {
		j := matchingBrace(s)
		if j > 0 {
			return sh.expandBraced(s[2:j], quoted), j + 1
		}
		return []string{"$"}, 1
	}
	if len(s) > 1 && strings.ContainsRune("?#@$*!-0", rune(s[1])) {
		name := string(s[1])
		if name == "@" && quoted {
			if len(sh.positional) == 0 {
				return []string{""}, 2
			}
			return append([]string(nil), sh.positional...), 2
		}
		if name == "*" && quoted {
			sep := " "
			if ifs := sh.varGetRaw("IFS"); len(ifs) > 0 {
				sep = ifs[:1]
			}
			return []string{strings.Join(sh.positional, sep)}, 2
		}
		return []string{sh.varGet(name)}, 2
	}
	i := 1
	for i < len(s) && (s[i] == '_' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9') {
		i++
	}
	if i == 1 {
		return []string{"$"}, 1
	}
	return []string{sh.varGet(s[1:i])}, i
}

func matchingBrace(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// expandBraced handles ${...}: plain, :- - := = :+ + :? ?,
// #length, :offset[:length], #pat ##pat %pat %%pat,
// /pat/repl //pat/repl, ^ ^^ , ,, and [@]/[n] for PIPESTATUS
// and positional. default/alternate words expand recursively
// and are exempt from nounset, as bash.
func (sh *shell) expandBraced(inner string, quoted bool) []string {
	// ${#var} length, ${#@} ${#*} count, ${##} etc
	if strings.HasPrefix(inner, "#") && len(inner) > 1 &&
		!strings.ContainsAny(inner[1:], ":-=+?/%^,") {
		name := inner[1:]
		if name == "@" || name == "*" {
			return []string{strconv.Itoa(len(sh.positional))}
		}
		if sh.opts.nounset && !sh.varIsset(name) {
			sh.expandError(fmt.Sprintf("%s: unbound variable", name), true)
			return []string{""}
		}
		return []string{strconv.Itoa(len([]rune(sh.varGetRaw(name))))}
	}
	// name is leading alnum/_/@/*/#/?/$/!/- or digits
	i := 0
	if i < len(inner) && strings.ContainsRune("@*#?$!-", rune(inner[i])) {
		i++
	} else {
		for i < len(inner) && (inner[i] == '_' || inner[i] >= 'a' && inner[i] <= 'z' ||
			inner[i] >= 'A' && inner[i] <= 'Z' || inner[i] >= '0' && inner[i] <= '9') {
			i++
		}
	}
	name, rest := inner[:i], inner[i:]
	if name == "" {
		return []string{"${" + inner + "}"}
	}
	// subscript: ${PIPESTATUS[0]}, ${PIPESTATUS[@]}, ${@[1]}
	if strings.HasPrefix(rest, "[") {
		if j := strings.IndexByte(rest, ']'); j > 0 {
			sub := rest[1:j]
			var vals []string
			switch name {
			case "PIPESTATUS":
				for _, c := range sh.pipeStatus {
					vals = append(vals, strconv.Itoa(c))
				}
			case "@", "*":
				vals = sh.positional
			default:
				vals = []string{sh.varGet(name)}
			}
			if sub == "@" || sub == "*" {
				if quoted && sub == "@" {
					if len(vals) == 0 {
						return []string{""}
					}
					return append([]string(nil), vals...)
				}
				return []string{strings.Join(vals, " ")}
			}
			if n, err := strconv.Atoi(sub); err == nil && n >= 0 && n < len(vals) {
				return []string{vals[n]}
			}
			if sh.opts.nounset {
				sh.expandError(fmt.Sprintf("%s[%s]: unbound variable", name, sub), true)
			}
			return []string{""}
		}
	}
	if rest == "" {
		if name == "@" && quoted {
			if len(sh.positional) == 0 {
				return []string{""}
			}
			return append([]string(nil), sh.positional...)
		}
		if name == "*" && quoted {
			sep := " "
			if ifs := sh.varGetRaw("IFS"); len(ifs) > 0 {
				sep = ifs[:1]
			}
			return []string{strings.Join(sh.positional, sep)}
		}
		return []string{sh.varGet(name)}
	}
	isset := sh.varIsset(name)
	val := sh.varGetRaw(name)
	// operators with a word: :- - := = :+ + :? ?
	for _, op := range []string{":-", ":=", ":+", ":?", "-", "=", "+", "?"} {
		if strings.HasPrefix(rest, op) {
			word := rest[len(op):]
			colon := strings.HasPrefix(op, ":")
			trigger := !isset || (colon && val == "")
			switch op[len(op)-1] {
			case '-':
				if trigger {
					return []string{sh.expandWordNoSplit(word)}
				}
				return []string{val}
			case '=':
				if trigger {
					v := sh.expandWordNoSplit(word)
					if validName(name) {
						sh.setVar(name, v)
					}
					return []string{v}
				}
				return []string{val}
			case '+':
				if !trigger {
					return []string{sh.expandWordNoSplit(word)}
				}
				return []string{""}
			case '?':
				if trigger {
					msg := sh.expandWordNoSplit(word)
					if msg == "" {
						msg = "parameter null or not set"
					}
					sh.expandError(fmt.Sprintf("%s: %s", name, msg), true)
					return []string{""}
				}
				return []string{val}
			}
		}
	}
	if sh.opts.nounset && !isset {
		sh.expandError(fmt.Sprintf("%s: unbound variable", name), true)
		return []string{""}
	}
	switch {
	case strings.HasPrefix(rest, ":"):
		// substring ${var:offset[:length]}; negative offset
		// needs a space or parens in bash, accept -N too
		parts := strings.Split(rest[1:], ":")
		runes := []rune(val)
		offset, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
		if offset < 0 {
			offset += len(runes)
			if offset < 0 {
				offset = 0
			}
		}
		if offset > len(runes) {
			return []string{""}
		}
		runes = runes[offset:]
		if len(parts) > 1 {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
				if n < 0 {
					if len(runes)+n >= 0 {
						runes = runes[:len(runes)+n]
					}
				} else if n < len(runes) {
					runes = runes[:n]
				}
			}
		}
		return []string{string(runes)}
	case strings.HasPrefix(rest, "##"):
		return []string{trimPattern(sh, val, rest[2:], true, true)}
	case strings.HasPrefix(rest, "#"):
		return []string{trimPattern(sh, val, rest[1:], true, false)}
	case strings.HasPrefix(rest, "%%"):
		return []string{trimPattern(sh, val, rest[2:], false, true)}
	case strings.HasPrefix(rest, "%"):
		return []string{trimPattern(sh, val, rest[1:], false, false)}
	case strings.HasPrefix(rest, "//"):
		pat, repl := splitSlash(rest[2:])
		return []string{replacePattern(sh, val, pat, repl, true)}
	case strings.HasPrefix(rest, "/"):
		pat, repl := splitSlash(rest[1:])
		return []string{replacePattern(sh, val, pat, repl, false)}
	case rest == "^":
		return []string{caseFirst(val, true)}
	case rest == "^^":
		return []string{strings.ToUpper(val)}
	case rest == ",":
		return []string{caseFirst(val, false)}
	case rest == ",,":
		return []string{strings.ToLower(val)}
	}
	return []string{val}
}

func caseFirst(s string, upper bool) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if upper {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	} else {
		r[0] = []rune(strings.ToLower(string(r[0])))[0]
	}
	return string(r)
}

func splitSlash(s string) (string, string) {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '/' {
			return s[:i], s[i+1:]
		}
	}
	return s, ""
}

// trimPattern removes shortest/longest prefix or suffix matching
// a glob pattern (${var#pat} family).
func trimPattern(sh *shell, val, pat string, prefix, longest bool) string {
	pat = sh.expandWordNoSplit(pat)
	best := -1
	for i := 0; i <= len(val); i++ {
		var cand string
		if prefix {
			cand = val[:i]
		} else {
			cand = val[i:]
		}
		if sh.matchPattern(pat, cand) {
			if longest {
				best = i // keep scanning for longer
			} else {
				best = i
				break
			}
		}
	}
	if best < 0 {
		return val
	}
	if prefix {
		return val[best:]
	}
	return val[:best]
}

func replacePattern(sh *shell, val, pat, repl string, all bool) string {
	pat = sh.expandWordNoSplit(pat)
	repl = sh.expandWordNoSplit(repl)
	anchoredStart := strings.HasPrefix(pat, "#")
	anchoredEnd := strings.HasPrefix(pat, "%")
	pat = strings.TrimPrefix(strings.TrimPrefix(pat, "#"), "%")
	var b strings.Builder
	i := 0
	replaced := false
	for i <= len(val) {
		if all || !replaced {
			// longest match at i
			matchEnd := -1
			for j := len(val); j >= i; j-- {
				if anchoredStart && i != 0 {
					break
				}
				if anchoredEnd && j != len(val) {
					continue
				}
				if sh.matchPattern(pat, val[i:j]) {
					matchEnd = j
					break
				}
			}
			if matchEnd >= 0 && (matchEnd > i || pat == "") {
				b.WriteString(repl)
				replaced = true
				if matchEnd == i {
					if i < len(val) {
						b.WriteByte(val[i])
						i++
					} else {
						break
					}
				} else {
					i = matchEnd
				}
				continue
			}
		}
		if i >= len(val) {
			break
		}
		b.WriteByte(val[i])
		i++
	}
	return b.String()
}

// expandDollar is the single-value form used by heredocs and PS4.
func (sh *shell) expandDollar(s string) (string, int) {
	vals, n := sh.expandDollarFields(s, false)
	return strings.Join(vals, " "), n
}

// subst runs command substitution in a subshell copy: vars, opts,
// traps, and cwd changes do not leak; errexit is cleared unless
// inherit_errexit; ERR/DEBUG traps inherit only under
// errtrace/functrace (trapDepth). exit status lands in
// sh.substExit for assignment-status semantics.
func (sh *shell) subst(cmd string) string {
	sub := *sh
	var buf bytes.Buffer
	sub.stdout = &buf
	vars := map[string]string{}
	for k, v := range sh.vars {
		vars[k] = v
	}
	sub.vars = vars
	traps := map[string]string{}
	for k, v := range sh.traps {
		traps[k] = v
	}
	sub.traps = traps
	sub.exitFlag = false
	sub.breakFlag, sub.continueFlag, sub.returnFlag = false, false, false
	sub.trapDepth++
	sub.sourceKind = "subst"
	if !sh.shoptOn("inherit_errexit") {
		sub.opts.errexit = false
	}
	cwd, _ := os.Getwd()
	code := sub.runLine(cmd)
	os.Chdir(cwd)
	sh.substExit = code
	sh.lastExit = code
	if sub.expandErr != "" && sh.expandErr == "" {
		// nounset inside $(...) under -u: bash exits the shell
		// when the substitution is in an assignment/argument?
		// observed: error printed, outer command gets empty.
		// keep the error visible but not fatal here; the
		// assignment status carries the failure.
		fmt.Fprintf(sh.stderr, "cash: %s\n", sub.expandErr)
	}
	return strings.TrimRight(buf.String(), "\n")
}

// ---------- node exec ----------

func (n *listNode) exec(sh *shell, in value) (value, int) {
	var out value
	exit := sh.lastExit
	for _, item := range n.items {
		if sh.breakFlag || sh.continueFlag || sh.returnFlag || sh.exitFlag {
			break
		}
		sh.notifyJobs()
		out, exit = item.exec(sh, in)
		sh.lastExit = exit
		sh.afterCommand(exit)
		if sh.exitFlag {
			exit = sh.exitCode
			break
		}
	}
	return out, exit
}

func (n *andOrNode) exec(sh *shell, in value) (value, int) {
	// non-final operands are errexit/ERR-exempt; the final
	// operand inherits the surrounding context and is evaluated
	// by the enclosing list (or chunk/group wrapper). when the
	// list's failure comes from a non-final operand (short
	// circuit), suppress the enclosing evaluation entirely:
	// bash -e 'false && echo; echo yes' prints yes.
	executedFinal := false
	sh.exemptDepth++
	out, exit := n.first.exec(sh, in)
	sh.exemptDepth--
	sh.suppressAfter = false
	for idx, r := range n.rest {
		if r.op == "&&" && exit != 0 {
			continue
		}
		if r.op == "||" && exit == 0 {
			continue
		}
		if idx < len(n.rest)-1 {
			sh.exemptDepth++
			out, exit = r.n.exec(sh, in)
			sh.exemptDepth--
			sh.suppressAfter = false
			executedFinal = false
		} else {
			out, exit = r.n.exec(sh, in)
			executedFinal = true
		}
		sh.lastExit = exit
		if sh.exitFlag {
			break
		}
	}
	if exit != 0 && !executedFinal {
		sh.suppressAfter = true
	}
	return out, exit
}

func (n *negNode) exec(sh *shell, in value) (value, int) {
	sh.exemptDepth++
	out, code := n.body.exec(sh, in)
	sh.exemptDepth--
	if code == 0 {
		code = 1
	} else {
		code = 0
	}
	sh.lastExit = code
	// ! negation is an errexit/ERR exception for the whole
	// negated pipeline, even as a &&/|| final operand
	sh.suppressAfter = true
	return out, code
}

func (n *pipeNode) exec(sh *shell, in value) (value, int) {
	cur := in
	codes := make([]int, len(n.stages))
	sh.pipeDepth++
	savedBlocked := sh.stdinBlocked
	for idx, stage := range n.stages {
		sh.stdinBlocked = savedBlocked || idx > 0
		last := idx == len(n.stages)-1
		// every stage is a subshell in bash except, with
		// lastpipe and no job control, the last. snapshot and
		// restore shell state around non-persisting stages;
		// errexit inside a stage aborts that stage only, the
		// pipeline status decides the shell's fate.
		persist := last && sh.shoptOn("lastpipe") && !sh.opts.monitor
		snap := sh.snapshot()
		if last {
			out, code := stage.exec(sh, cur)
			cur, codes[idx] = out, code
		} else {
			var buf bytes.Buffer
			saved := sh.stdout
			sh.stdout = &buf
			out, code := stage.exec(sh, cur)
			sh.stdout = saved
			if out.objects == nil && buf.Len() > 0 {
				out = value{nil, buf.String(), "text"}
			}
			cur, codes[idx] = out, code
		}
		if sh.exitFlag {
			codes[idx] = sh.exitCode
		}
		if !persist {
			sh.restore(snap)
		} else {
			sh.exitFlag = snap.exitFlag
		}
	}
	sh.stdinBlocked = savedBlocked
	sh.pipeDepth--
	sh.pipeStatus = codes
	exit := codes[len(codes)-1]
	if sh.opts.pipefail {
		exit = 0
		for _, c := range codes {
			if c != 0 {
				exit = c
			}
		}
	}
	sh.lastExit = exit
	return cur, exit
}

// snapshot/restore: subshell isolation for pipeline stages and
// ( ... ) — vars, funcs, opts, traps, positional, cwd, flags.
type shellSnapshot struct {
	vars       map[string]string
	funcs      map[string]node
	aliases    map[string]string
	traps      map[string]string
	opts       shellOptions
	shopts     map[string]bool
	positional []string
	cwd        string
	cwdLogical string
	exitFlag   bool
	exitCode   int
	breakFlag  bool
	contFlag   bool
	returnFlag bool
	zero       string
}

func copyMap[V any](m map[string]V) map[string]V {
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (sh *shell) snapshot() shellSnapshot {
	sh.ensureInit()
	cwd, _ := os.Getwd()
	return shellSnapshot{
		vars: copyMap(sh.vars), funcs: copyMap(sh.funcs),
		aliases: copyMap(sh.aliases), traps: copyMap(sh.traps),
		opts: sh.opts, shopts: copyMap(sh.shopts),
		positional: append([]string(nil), sh.positional...),
		cwd:        cwd, cwdLogical: sh.cwdLogical,
		exitFlag: sh.exitFlag, exitCode: sh.exitCode,
		breakFlag: sh.breakFlag, contFlag: sh.continueFlag,
		returnFlag: sh.returnFlag, zero: sh.zero,
	}
}

func (sh *shell) restore(s shellSnapshot) {
	sh.vars, sh.funcs, sh.aliases, sh.traps = s.vars, s.funcs, s.aliases, s.traps
	sh.opts, sh.shopts, sh.positional = s.opts, s.shopts, s.positional
	sh.cwdLogical = s.cwdLogical
	sh.exitFlag, sh.exitCode = s.exitFlag, s.exitCode
	sh.breakFlag, sh.continueFlag, sh.returnFlag = s.breakFlag, s.contFlag, s.returnFlag
	sh.zero = s.zero
	if s.cwd != "" {
		os.Chdir(s.cwd)
	}
}

func (n *ifNode) exec(sh *shell, in value) (value, int) {
	sh.exemptDepth++
	_, code := n.cond.exec(sh, in)
	sh.exemptDepth--
	sh.lastExit = code
	if sh.exitFlag {
		return value{nil, "", "text"}, sh.exitCode
	}
	if code == 0 {
		return sh.execAndAfter(n.then, in)
	}
	if n.els != nil {
		return sh.execAndAfter(n.els, in)
	}
	return value{nil, "", "text"}, 0
}

func (n *forNode) exec(sh *shell, in value) (value, int) {
	var words []string
	if len(n.words) == 0 {
		words = sh.positional
	}
	for _, w := range n.words {
		words = append(words, sh.expandWord(w)...)
	}
	if sh.expandErr != "" {
		return value{nil, "", "text"}, sh.expansionFailure()
	}
	var out value
	exit := 0
	sh.loopDepth++
	defer func() { sh.loopDepth-- }()
	for _, w := range words {
		sh.setVar(n.varName, w)
		out, exit = sh.execAndAfter(n.body, in)
		if sh.continueFlag {
			if sh.contLevels > 1 {
				sh.contLevels--
				return out, exit
			}
			sh.continueFlag = false
			continue
		}
		if sh.breakFlag {
			if sh.breakLevels > 1 {
				sh.breakLevels--
				return out, exit
			}
			sh.breakFlag = false
			break
		}
		if sh.returnFlag || sh.exitFlag {
			break
		}
	}
	return out, exit
}

func (n *arithForNode) exec(sh *shell, in value) (value, int) {
	parts := strings.Split(n.header, ";")
	for len(parts) < 3 {
		parts = append(parts, "")
	}
	sh.arith(strings.TrimSpace(parts[0]))
	var out value
	exit := 0
	sh.loopDepth++
	defer func() { sh.loopDepth-- }()
	for iter := 0; iter < 1000000; iter++ {
		if cond := strings.TrimSpace(parts[1]); cond != "" && sh.arith(cond) == 0 {
			break
		}
		out, exit = sh.execAndAfter(n.body, in)
		if sh.breakFlag {
			if sh.breakLevels > 1 {
				sh.breakLevels--
				return out, exit
			}
			sh.breakFlag = false
			break
		}
		if sh.continueFlag && sh.contLevels > 1 {
			sh.contLevels--
			return out, exit
		}
		if sh.returnFlag || sh.exitFlag {
			break
		}
		sh.continueFlag = false
		sh.arith(strings.TrimSpace(parts[2]))
	}
	return out, exit
}

func (n *whileNode) exec(sh *shell, in value) (value, int) {
	var out value
	exit := 0
	sh.loopDepth++
	defer func() { sh.loopDepth-- }()
	for iter := 0; iter < 1000000; iter++ {
		sh.exemptDepth++
		_, code := n.cond.exec(sh, in)
		sh.exemptDepth--
		sh.lastExit = code
		if sh.exitFlag {
			return out, sh.exitCode
		}
		if (code == 0) == n.until {
			break
		}
		out, exit = sh.execAndAfter(n.body, in)
		if sh.continueFlag {
			if sh.contLevels > 1 {
				sh.contLevels--
				return out, exit
			}
			sh.continueFlag = false
			continue
		}
		if sh.breakFlag {
			if sh.breakLevels > 1 {
				sh.breakLevels--
				return out, exit
			}
			sh.breakFlag = false
			break
		}
		if sh.returnFlag || sh.exitFlag {
			break
		}
	}
	return out, exit
}

func (n *funcDefNode) exec(sh *shell, in value) (value, int) {
	sh.ensureInit()
	sh.funcs[n.name] = n.body
	return value{nil, "", "text"}, 0
}

func (n *subshellNode) exec(sh *shell, in value) (value, int) {
	snap := sh.snapshot()
	sh.trapDepth++
	out, code := sh.execAndAfter(n.body, in)
	sh.trapDepth--
	if sh.exitFlag {
		code = sh.exitCode
	}
	// errexit/exit inside a subshell ends the subshell, not the
	// parent; the status is evaluated by the enclosing list
	sh.restore(snap)
	sh.lastExit = code
	return out, code
}

func (n *groupNode) exec(sh *shell, in value) (value, int) {
	return sh.execAndAfter(n.body, in)
}

func (n *arithNode) exec(sh *shell, in value) (value, int) {
	v := sh.arith(n.expr)
	if sh.expandErr != "" {
		return value{nil, "", "text"}, sh.expansionFailure()
	}
	if v != 0 {
		return value{nil, "", "text"}, 0
	}
	return value{nil, "", "text"}, 1
}

func (n *simpleNode) exec(sh *shell, in value) (value, int) {
	return sh.runSimple(n, in)
}

// expansionFailure consumes a recorded expansion error: prints
// it, sets fatal exit for nounset-class errors outside the
// interactive loop, returns the command's exit code.
func (sh *shell) expansionFailure() int {
	msg, fatal, failglob := sh.expandErr, sh.expandFatal, sh.expandFailglob
	fatalCode := sh.expandFatalCode
	sh.expandErr, sh.expandFatal, sh.expandFailglob, sh.expandFatalCode = "", false, false, 0
	if msg != "" {
		fmt.Fprintf(sh.stderr, "cash: %s\n", msg)
	}
	code := 1
	if fatal {
		if fatalCode != 0 {
			code = fatalCode
		} else if sh.sourceKind == "c" && !failglob {
			code = 127
		}
		if !sh.inInteractiveLoop {
			sh.exitFlag = true
			sh.exitCode = code
		}
	}
	sh.lastExit = code
	return code
}

// arithmetic: integers, vars (bare or $), + - * / % ** << >>,
// comparisons, && || ! ~, ternary, assignment (= += -= *= /= %=),
// pre/post ++/--, parentheses. nounset: unset var is an error.
func (sh *shell) arith(expr string) int {
	p := &arithParser{sh: sh, s: expr}
	v := p.parseAssign()
	return v
}

type arithParser struct {
	sh  *shell
	s   string
	pos int
}

func (p *arithParser) skip() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t') {
		p.pos++
	}
}
func (p *arithParser) eat(op string) bool {
	p.skip()
	if strings.HasPrefix(p.s[p.pos:], op) {
		p.pos += len(op)
		return true
	}
	return false
}

func (p *arithParser) parseAssign() int {
	p.skip()
	// name (=|+=|-=|*=|/=|%=) expr  — lookahead for bare name
	save := p.pos
	if name, ok := p.scanName(); ok {
		p.skip()
		for _, op := range []string{"+=", "-=", "*=", "/=", "%=", "="} {
			if strings.HasPrefix(p.s[p.pos:], op) && !strings.HasPrefix(p.s[p.pos:], "==") {
				p.pos += len(op)
				rhs := p.parseAssign()
				cur := p.varValue(name)
				var v int
				switch op {
				case "=":
					v = rhs
				case "+=":
					v = cur + rhs
				case "-=":
					v = cur - rhs
				case "*=":
					v = cur * rhs
				case "/=":
					if rhs != 0 {
						v = cur / rhs
					}
				case "%=":
					if rhs != 0 {
						v = cur % rhs
					}
				}
				p.sh.setVar(name, strconv.Itoa(v))
				return v
			}
		}
	}
	p.pos = save
	v := p.parseTernary()
	return v
}

func (p *arithParser) scanName() (string, bool) {
	p.skip()
	start := p.pos
	if start < len(p.s) && p.s[start] == '$' {
		start++
	}
	i := start
	for i < len(p.s) && (p.s[i] == '_' || p.s[i] >= 'a' && p.s[i] <= 'z' ||
		p.s[i] >= 'A' && p.s[i] <= 'Z' || p.s[i] >= '0' && p.s[i] <= '9') {
		i++
	}
	if i == start {
		return "", false
	}
	name := p.s[start:i]
	if !validName(name) {
		return "", false
	}
	p.pos = i
	return name, true
}

func (p *arithParser) varValue(name string) int {
	if p.sh.opts.nounset && !p.sh.varIsset(name) {
		p.sh.expandError(fmt.Sprintf("%s: unbound variable", name), true)
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(p.sh.varGetRaw(name)))
	return n
}

func (p *arithParser) parseTernary() int {
	v := p.parseOr()
	if p.eat("?") {
		then := p.parseAssign()
		p.eat(":")
		els := p.parseAssign()
		if v != 0 {
			return then
		}
		return els
	}
	return v
}
func (p *arithParser) parseOr() int {
	v := p.parseAnd()
	for p.eat("||") {
		r := p.parseAnd()
		if v != 0 || r != 0 {
			v = 1
		} else {
			v = 0
		}
	}
	return v
}
func (p *arithParser) parseAnd() int {
	v := p.parseEquality()
	for p.eat("&&") {
		r := p.parseEquality()
		if v != 0 && r != 0 {
			v = 1
		} else {
			v = 0
		}
	}
	return v
}
func (p *arithParser) parseEquality() int {
	v := p.parseCompare()
	for {
		if p.eat("==") {
			if v == p.parseCompare() {
				v = 1
			} else {
				v = 0
			}
		} else if p.eat("!=") {
			if v != p.parseCompare() {
				v = 1
			} else {
				v = 0
			}
		} else {
			return v
		}
	}
}
func (p *arithParser) parseCompare() int {
	v := p.parseShift()
	for {
		switch {
		case p.eat("<="):
			v = boolInt(v <= p.parseShift())
		case p.eat(">="):
			v = boolInt(v >= p.parseShift())
		case p.eat("<"):
			v = boolInt(v < p.parseShift())
		case p.eat(">"):
			v = boolInt(v > p.parseShift())
		default:
			return v
		}
	}
}
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
func (p *arithParser) parseShift() int {
	v := p.parseAdd()
	for {
		if p.eat("<<") {
			v <<= uint(p.parseAdd())
		} else if p.eat(">>") {
			v >>= uint(p.parseAdd())
		} else {
			return v
		}
	}
}
func (p *arithParser) parseAdd() int {
	v := p.parseTerm()
	for {
		p.skip()
		if p.pos >= len(p.s) {
			return v
		}
		switch p.s[p.pos] {
		case '+':
			if strings.HasPrefix(p.s[p.pos:], "++") {
				return v
			}
			p.pos++
			v += p.parseTerm()
		case '-':
			if strings.HasPrefix(p.s[p.pos:], "--") {
				return v
			}
			p.pos++
			v -= p.parseTerm()
		default:
			return v
		}
	}
}
func (p *arithParser) parseTerm() int {
	v := p.parseFactor()
	for {
		p.skip()
		if p.pos >= len(p.s) {
			return v
		}
		switch {
		case strings.HasPrefix(p.s[p.pos:], "**"):
			p.pos += 2
			r := p.parseFactor()
			v = intPow(v, r)
		case p.s[p.pos] == '*':
			p.pos++
			v *= p.parseFactor()
		case p.s[p.pos] == '/':
			p.pos++
			if r := p.parseFactor(); r != 0 {
				v /= r
			} else {
				v = 0
			}
		case p.s[p.pos] == '%':
			p.pos++
			if r := p.parseFactor(); r != 0 {
				v %= r
			} else {
				v = 0
			}
		default:
			return v
		}
	}
}
func intPow(base, exp int) int {
	if exp < 0 {
		return 0
	}
	v := 1
	for i := 0; i < exp; i++ {
		v *= base
	}
	return v
}
func (p *arithParser) parseFactor() int {
	p.skip()
	if p.pos >= len(p.s) {
		return 0
	}
	// pre ++/--
	if strings.HasPrefix(p.s[p.pos:], "++") || strings.HasPrefix(p.s[p.pos:], "--") {
		delta := 1
		if p.s[p.pos] == '-' {
			delta = -1
		}
		p.pos += 2
		if name, ok := p.scanName(); ok {
			v := p.varValue(name) + delta
			p.sh.setVar(name, strconv.Itoa(v))
			return v
		}
		return 0
	}
	switch p.s[p.pos] {
	case '(':
		p.pos++
		v := p.parseAssign()
		p.eat(")")
		return v
	case '-':
		p.pos++
		return -p.parseFactor()
	case '+':
		p.pos++
		return p.parseFactor()
	case '!':
		p.pos++
		return boolInt(p.parseFactor() == 0)
	case '~':
		p.pos++
		return ^p.parseFactor()
	}
	// number literal (decimal, 0x hex, 0 octal)
	if p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
		start := p.pos
		for p.pos < len(p.s) && (p.s[p.pos] >= '0' && p.s[p.pos] <= '9' ||
			p.s[p.pos] >= 'a' && p.s[p.pos] <= 'f' || p.s[p.pos] >= 'A' && p.s[p.pos] <= 'F' ||
			p.s[p.pos] == 'x' || p.s[p.pos] == 'X') {
			p.pos++
		}
		n, _ := strconv.ParseInt(p.s[start:p.pos], 0, 64)
		return int(n)
	}
	// name, with optional post ++/--
	save := p.pos
	if name, ok := p.scanName(); ok {
		if n, err := strconv.Atoi(name); err == nil {
			return n
		}
		v := p.varValue(name)
		p.skip()
		if strings.HasPrefix(p.s[p.pos:], "++") {
			p.pos += 2
			p.sh.setVar(name, strconv.Itoa(v+1))
		} else if strings.HasPrefix(p.s[p.pos:], "--") {
			p.pos += 2
			p.sh.setVar(name, strconv.Itoa(v-1))
		}
		return v
	}
	p.pos = save
	// $var / ${var} / $? forms
	if p.s[p.pos] == '$' {
		vals, n := p.sh.expandDollarFields(p.s[p.pos:], false)
		p.pos += n
		v, _ := strconv.Atoi(strings.TrimSpace(strings.Join(vals, " ")))
		return v
	}
	p.pos++
	return 0
}
