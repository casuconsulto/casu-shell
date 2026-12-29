package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// raw lexer: words keep quotes/$() for expansion at exec time.
type rtok struct{ kind, val string }

func rlex(s string) ([]rtok, error) {
	var toks []rtok
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '\n' || c == ';' {
			if strings.HasPrefix(s[i:], ";;") {
				toks = append(toks, rtok{"op", ";;"})
				i += 2
			} else {
				toks = append(toks, rtok{"op", ";"})
				i++
			}
			continue
		}
		if c == '#' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		matched := false
		for _, op := range []string{"&&", "||", "&>>", "&>", ">>", "2>&1", "2>", "|", ">", "<", "(", ")", "{", "}", "&"} {
			if strings.HasPrefix(s[i:], op) {
				// { } only operators as standalone-ish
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
			if c == '`' {
				j := strings.IndexByte(s[i+1:], '`')
				if j < 0 {
					return nil, fmt.Errorf("unterminated backquote")
				}
				i += j + 2
				continue
			}
			if c == '\\' && i+1 < len(s) {
				i++
			}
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
type simpleNode struct {
	words   []string
	redir   map[string]string
	merge   bool
	heredoc *heredocSpec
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

type parser struct {
	toks     []rtok
	pos      int
	heredocs []heredocSpec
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
	clean, heredocs, err := extractHeredocs(s)
	if err != nil {
		return nil, err
	}
	toks, err := rlex(clean)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks, heredocs: heredocs}
	n := p.parseList(nil)
	if p.pos < len(p.toks) {
		return nil, fmt.Errorf("unexpected token %q", p.toks[p.pos].val)
	}
	return n, nil
}

func (p *parser) parseList(stopWords map[string]bool) node {
	var items []node
	p.skipSemis()
	for {
		t, ok := p.peek()
		if !ok || (t.kind == "op" && (t.val == ")" || t.val == "}" || t.val == ";;")) {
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
	stages := []node{p.parseCommand()}
	for p.isOp("|") {
		p.next()
		p.skipSemis()
		stages = append(stages, p.parseCommand())
	}
	if len(stages) == 1 {
		return stages[0]
	}
	return &pipeNode{stages}
}

// parseCommand: primary plus trailing redirects on compound commands
// (while ... done <<EOF, { ...; } >file). simple commands handle
// their own redirects in parsePrimary.
func (p *parser) parseCommand() node {
	n := p.parsePrimary()
	if _, isSimple := n.(*simpleNode); isSimple {
		return n
	}
	redir := map[string]string{}
	merge := false
	var heredoc *heredocSpec
	for {
		t, ok := p.peek()
		if !ok || t.kind != "op" {
			break
		}
		if t.val == ">" || t.val == ">>" || t.val == "<" || t.val == "2>" || t.val == "&>" || t.val == "&>>" {
			op := p.next().val
			if op == "&>" {
				op, merge = ">", true
			}
			if op == "&>>" {
				op, merge = ">>", true
			}
			if _, ok := p.peek(); ok {
				target := p.next().val
				if idx, isHD := heredocIndex(target); isHD && idx < len(p.heredocs) {
					spec := p.heredocs[idx]
					heredoc = &spec
				} else {
					redir[op] = target
				}
			}
			continue
		}
		if t.val == "2>&1" {
			p.next()
			merge = true
			continue
		}
		break
	}
	if len(redir) == 0 && heredoc == nil && !merge {
		return n
	}
	return &redirNode{body: n, redir: redir, merge: merge, heredoc: heredoc}
}

func (p *parser) parsePrimary() node {
	// function definition: name ( ) body
	if t, ok := p.peek(); ok && t.kind == "word" && validName(t.val) &&
		p.pos+2 < len(p.toks) && p.toks[p.pos+1].val == "(" && p.toks[p.pos+2].val == ")" {
		name := p.next().val
		p.next()
		p.next()
		p.skipSemis()
		return &funcDefNode{name, p.parseCommand()}
	}
	if p.isWord("case") {
		p.next()
		word := ""
		if t, ok := p.peek(); ok {
			word = p.next().val
			_ = t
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
			if p.isOp(";;") {
				p.next()
			}
			p.skipSemis()
		}
		if p.isWord("esac") {
			p.next()
		}
		return cn
	}
	if p.isWord("if") {
		p.next()
		cond := p.parseList(map[string]bool{"then": true})
		p.next() // then
		then := p.parseList(map[string]bool{"else": true, "elif": true, "fi": true})
		var els node
		if p.isWord("elif") {
			// rewrite as nested if: consume elif as if
			p.toks[p.pos].val = "if"
			els = p.parseCommand()
			return &ifNode{cond, then, els}
		}
		if p.isWord("else") {
			p.next()
			els = p.parseList(map[string]bool{"fi": true})
		}
		if p.isWord("fi") {
			p.next()
		}
		return &ifNode{cond, then, els}
	}
	if p.isWord("for") {
		p.next()
		name := p.next().val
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
		if p.isWord("do") {
			p.next()
		}
		body := p.parseList(map[string]bool{"done": true})
		if p.isWord("done") {
			p.next()
		}
		return &forNode{name, words, body}
	}
	if p.isWord("while") || p.isWord("until") {
		until := p.next().val == "until"
		cond := p.parseList(map[string]bool{"do": true})
		if p.isWord("do") {
			p.next()
		}
		body := p.parseList(map[string]bool{"done": true})
		if p.isWord("done") {
			p.next()
		}
		return &whileNode{cond, body, until}
	}
	if p.isOp("(") {
		p.next()
		body := p.parseList(nil)
		if p.isOp(")") {
			p.next()
		}
		return &subshellNode{body}
	}
	if p.isOp("{") {
		p.next()
		body := p.parseList(nil)
		if p.isOp("}") {
			p.next()
		}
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
		if t.val == ">" || t.val == ">>" || t.val == "<" || t.val == "2>" || t.val == "&>" || t.val == "&>>" {
			op := p.next().val
			if op == "&>" {
				op, sn.merge = ">", true
			}
			if op == "&>>" {
				op, sn.merge = ">>", true
			}
			if _, ok := p.peek(); ok {
				target := p.next().val
				if idx, isHD := heredocIndex(target); isHD && idx < len(p.heredocs) {
					spec := p.heredocs[idx]
					sn.heredoc = &spec
				} else {
					sn.redir[op] = target
				}
			}
			continue
		}
		if t.val == "2>&1" {
			p.next()
			sn.merge = true
			continue
		}
		break
	}
	return sn
}

// ---------- expansion ----------

func (sh *shell) varGet(name string) string {
	if name == "?" {
		return strconv.Itoa(sh.lastExit)
	}
	if name == "$" {
		return strconv.Itoa(os.Getpid())
	}
	if name == "!" {
		sh.ensureInit()
		if j := sh.jobs.get(sh.lastBgID); j != nil && j.pid() > 0 {
			return strconv.Itoa(j.pid())
		}
		if sh.lastBgID > 0 {
			return strconv.Itoa(sh.lastBgID)
		}
		return ""
	}
	if name == "0" {
		if sh.zero != "" {
			return sh.zero
		}
		return "casu-shell"
	}
	if name == "#" {
		return strconv.Itoa(len(sh.positional))
	}
	if name == "@" || name == "*" {
		return strings.Join(sh.positional, " ")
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

func (sh *shell) expandWord(raw string) []string {
	var b strings.Builder
	glob := false
	i := 0
	if strings.HasPrefix(raw, "~/") || raw == "~" {
		b.WriteString(os.Getenv("HOME"))
		i = 1
	}
	for i < len(raw) {
		c := raw[i]
		switch {
		case c == '\'':
			j := strings.IndexByte(raw[i+1:], '\'')
			b.WriteString(raw[i+1 : i+1+j])
			i += j + 2
		case c == '"':
			i++
			for i < len(raw) && raw[i] != '"' {
				if raw[i] == '\\' && i+1 < len(raw) {
					i++
					b.WriteByte(raw[i])
					i++
				} else if raw[i] == '$' {
					v, n := sh.expandDollar(raw[i:])
					b.WriteString(v)
					i += n
				} else if raw[i] == '`' {
					j := strings.IndexByte(raw[i+1:], '`')
					b.WriteString(sh.subst(raw[i+1 : i+1+j]))
					i += j + 2
				} else {
					b.WriteByte(raw[i])
					i++
				}
			}
			i++
		case c == '$' && i+2 < len(raw) && raw[i+1] == '(' && raw[i+2] == '(':
			j := strings.Index(raw[i:], "))")
			if j < 0 {
				b.WriteString(raw[i:])
				i = len(raw)
			} else {
				b.WriteString(strconv.Itoa(sh.arith(raw[i+3 : i+j])))
				i += j + 2
			}
		case c == '$' && i+1 < len(raw) && raw[i+1] == '(':
			depth := 0
			j := i
			for j < len(raw) {
				if raw[j] == '(' {
					depth++
				}
				if raw[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
				j++
			}
			b.WriteString(sh.subst(raw[i+2 : j]))
			i = j + 1
		case c == '$':
			v, n := sh.expandDollar(raw[i:])
			b.WriteString(v)
			i += n
		case c == '`':
			j := strings.IndexByte(raw[i+1:], '`')
			b.WriteString(sh.subst(raw[i+1 : i+1+j]))
			i += j + 2
		case c == '\\' && i+1 < len(raw):
			i++
			b.WriteByte(raw[i])
			i++
		default:
			if c == '*' || c == '?' || c == '[' {
				glob = true
			}
			b.WriteByte(c)
			i++
		}
	}
	s := b.String()
	if glob {
		if matches, err := filepath.Glob(s); err == nil && len(matches) > 0 {
			sort.Strings(matches)
			return matches
		}
	}
	return []string{s}
}

func (sh *shell) expandDollar(s string) (string, int) {
	if strings.HasPrefix(s, "${") {
		j := strings.IndexByte(s, '}')
		if j > 0 {
			inner := s[2:j]
			// ${VAR:-default}
			if k, def, ok := strings.Cut(inner, ":-"); ok {
				if v := sh.varGet(k); v != "" {
					return v, j + 1
				}
				return def, j + 1
			}
			return sh.varGet(inner), j + 1
		}
	}
	if len(s) > 1 && (s[1] == '?' || s[1] == '#' || s[1] == '@' || s[1] == '*' || s[1] == '$' || s[1] == '!' || s[1] == '0') {
		return sh.varGet(string(s[1])), 2
	}
	i := 1
	for i < len(s) && (s[i] == '_' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9') {
		i++
	}
	if i == 1 {
		return "$", 1
	}
	return sh.varGet(s[1:i]), i
}

func (sh *shell) subst(cmd string) string {
	sub := *sh
	var buf bytes.Buffer
	sub.stdout = &buf
	sub.runLine(cmd)
	return strings.TrimRight(buf.String(), "\n")
}

// ---------- node exec ----------

func (n *listNode) exec(sh *shell, in value) (value, int) {
	var out value
	exit := 0
	for _, item := range n.items {
		if sh.breakFlag || sh.returnFlag || sh.exitFlag {
			break
		}
		out, exit = item.exec(sh, in)
		sh.lastExit = exit
	}
	return out, exit
}
func (n *andOrNode) exec(sh *shell, in value) (value, int) {
	out, exit := n.first.exec(sh, in)
	for _, r := range n.rest {
		if r.op == "&&" && exit != 0 {
			continue
		}
		if r.op == "||" && exit == 0 {
			continue
		}
		out, exit = r.n.exec(sh, in)
	}
	return out, exit
}
func (n *pipeNode) exec(sh *shell, in value) (value, int) {
	cur := in
	exit := 0
	for idx, stage := range n.stages {
		if idx < len(n.stages)-1 {
			// capture stage output as pipeline value
			var buf bytes.Buffer
			saved := sh.stdout
			sh.stdout = &buf
			out, code := stage.exec(sh, cur)
			sh.stdout = saved
			if out.objects == nil && buf.Len() > 0 {
				out = value{nil, buf.String(), "text"}
			}
			cur, exit = out, code
		} else {
			cur, exit = stage.exec(sh, cur)
		}
	}
	return cur, exit
}
func (n *ifNode) exec(sh *shell, in value) (value, int) {
	_, code := n.cond.exec(sh, in)
	if code == 0 {
		return n.then.exec(sh, in)
	}
	if n.els != nil {
		return n.els.exec(sh, in)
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
	var out value
	exit := 0
	for _, w := range words {
		sh.vars[n.varName] = w
		out, exit = n.body.exec(sh, in)
		if sh.breakFlag {
			sh.breakFlag = false
			break
		}
		if sh.returnFlag {
			break
		}
	}
	return out, exit
}
func (n *whileNode) exec(sh *shell, in value) (value, int) {
	var out value
	exit := 0
	for iter := 0; iter < 100000; iter++ {
		_, code := n.cond.exec(sh, in)
		if (code == 0) == n.until {
			break
		}
		out, exit = n.body.exec(sh, in)
		if sh.breakFlag {
			sh.breakFlag = false
			break
		}
		if sh.returnFlag {
			break
		}
	}
	return out, exit
}
func (n *funcDefNode) exec(sh *shell, in value) (value, int) {
	sh.funcs[n.name] = n.body
	return value{nil, "", "text"}, 0
}
func (n *subshellNode) exec(sh *shell, in value) (value, int) {
	cwd, _ := os.Getwd()
	vars := map[string]string{}
	for k, v := range sh.vars {
		vars[k] = v
	}
	savedExit, savedCode := sh.exitFlag, sh.exitCode
	out, code := n.body.exec(sh, in)
	os.Chdir(cwd)
	sh.vars = vars
	sh.exitFlag, sh.exitCode = savedExit, savedCode
	return out, code
}
func (n *groupNode) exec(sh *shell, in value) (value, int) { return n.body.exec(sh, in) }
func (n *simpleNode) exec(sh *shell, in value) (value, int) {
	return sh.runSimple(n, in)
}

// arithmetic: integers, vars (bare or $), + - * / % parentheses, comparisons.
func (sh *shell) arith(expr string) int {
	pos := 0
	var parseExpr func() int
	skip := func() {
		for pos < len(expr) && expr[pos] == ' ' {
			pos++
		}
	}
	var parseFactor func() int
	parseFactor = func() int {
		skip()
		if pos >= len(expr) {
			return 0
		}
		if expr[pos] == '(' {
			pos++
			v := parseExpr()
			skip()
			if pos < len(expr) && expr[pos] == ')' {
				pos++
			}
			return v
		}
		if expr[pos] == '-' {
			pos++
			return -parseFactor()
		}
		if expr[pos] == '$' {
			pos++
		}
		start := pos
		for pos < len(expr) && (expr[pos] == '_' || expr[pos] >= 'a' && expr[pos] <= 'z' || expr[pos] >= 'A' && expr[pos] <= 'Z' || expr[pos] >= '0' && expr[pos] <= '9') {
			pos++
		}
		tok := expr[start:pos]
		if n, err := strconv.Atoi(tok); err == nil {
			return n
		}
		n, _ := strconv.Atoi(sh.varGet(tok))
		return n
	}
	parseTerm := func() int {
		v := parseFactor()
		for {
			skip()
			if pos >= len(expr) {
				return v
			}
			op := expr[pos]
			if op != '*' && op != '/' && op != '%' {
				return v
			}
			pos++
			r := parseFactor()
			switch op {
			case '*':
				v *= r
			case '/':
				if r != 0 {
					v /= r
				}
			case '%':
				if r != 0 {
					v %= r
				}
			}
		}
	}
	parseShift := func() int {
		v := parseTerm()
		for {
			skip()
			if pos+1 < len(expr) && expr[pos] == '<' && expr[pos+1] == '<' {
				pos += 2
				v <<= uint(parseTerm())
				continue
			}
			if pos+1 < len(expr) && expr[pos] == '>' && expr[pos+1] == '>' {
				pos += 2
				v >>= uint(parseTerm())
				continue
			}
			return v
		}
	}
	parseExpr = func() int {
		v := parseShift()
		for {
			skip()
			if pos >= len(expr) {
				return v
			}
			op := expr[pos]
			if op != '+' && op != '-' {
				return v
			}
			pos++
			r := parseShift()
			if op == '+' {
				v += r
			} else {
				v -= r
			}
		}
	}
	return parseExpr()
}
