package main

// brace expansion + pathname expansion (glob) ported from bash
// (docs/cash.md phase 2): {a,b}, {1..10}, {a..z..2}, nested and
// cross-product forms; glob *, ?, [...], extglob @() ?() *() +()
// !(), globstar **, dotglob, nocaseglob, nullglob, failglob,
// noglob (-f), globskipdots.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ---------- brace expansion ----------

// braceExpand expands one raw word (quotes still present) into
// raw variants. braces inside quotes, ${...}, $(...), or escaped
// do not expand; a brace group needs a comma or a valid range.
func braceExpand(raw string) []string {
	start, end, alts, ok := findBraceGroup(raw)
	if !ok {
		return []string{raw}
	}
	var out []string
	for _, alt := range alts {
		combined := raw[:start] + alt + raw[end+1:]
		out = append(out, braceExpand(combined)...)
		if len(out) > 10000 {
			break // runaway cross-product guard
		}
	}
	return out
}

// findBraceGroup locates the first expandable {...} at quote
// depth zero and returns its alternatives (range-expanded).
func findBraceGroup(s string) (int, int, []string, bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return 0, 0, nil, false
			}
			i += j + 1
		case '"':
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' {
					i++
				}
				i++
			}
		case '$':
			// skip ${...} and $(...) so their braces stay literal
			if i+1 < len(s) && (s[i+1] == '{' || s[i+1] == '(') {
				open, closeCh := s[i+1], byte('}')
				if open == '(' {
					closeCh = ')'
				}
				depth := 0
				for i < len(s) {
					if s[i] == open {
						depth++
					}
					if s[i] == closeCh {
						depth--
						if depth == 0 {
							break
						}
					}
					i++
				}
			}
		case '{':
			end, alts, ok := parseBraceGroup(s, i)
			if ok {
				return i, end, alts, true
			}
			// not a group; keep scanning after it so a later
			// real group still expands: echo {} {a,b}
		}
	}
	return 0, 0, nil, false
}

func parseBraceGroup(s string, start int) (int, []string, bool) {
	depth := 0
	var commas []int
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return 0, nil, false
			}
			i += j + 1
		case '"':
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' {
					i++
				}
				i++
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				inner := s[start+1 : i]
				if len(commas) > 0 {
					var alts []string
					prev := start + 1
					for _, c := range commas {
						alts = append(alts, s[prev:c])
						prev = c + 1
					}
					alts = append(alts, s[prev:i])
					return i, alts, true
				}
				if alts, ok := braceRange(inner); ok {
					return i, alts, true
				}
				return 0, nil, false
			}
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		}
	}
	return 0, nil, false
}

// braceRange: {1..10}, {01..10..2}, {-3..3}, {a..z}, {z..a..2}.
func braceRange(inner string) ([]string, bool) {
	parts := strings.Split(inner, "..")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, false
	}
	step := 1
	if len(parts) == 3 {
		n, err := strconv.Atoi(parts[2])
		if err != nil || n == 0 {
			return nil, false
		}
		step = n
		if step < 0 {
			step = -step
		}
	}
	// numeric range
	if isIntText(parts[0]) && isIntText(parts[1]) {
		lo, _ := strconv.Atoi(parts[0])
		hi, _ := strconv.Atoi(parts[1])
		// zero padding when either end has a leading zero
		width := 0
		for _, p := range parts[:2] {
			digits := strings.TrimPrefix(strings.TrimPrefix(p, "-"), "+")
			if len(digits) > 1 && digits[0] == '0' && len(p) > width {
				width = len(p)
			}
		}
		var out []string
		if lo <= hi {
			for v := lo; v <= hi; v += step {
				out = append(out, padInt(v, width))
				if len(out) > 10000 {
					break
				}
			}
		} else {
			for v := lo; v >= hi; v -= step {
				out = append(out, padInt(v, width))
				if len(out) > 10000 {
					break
				}
			}
		}
		return out, true
	}
	// single-letter range
	if len(parts[0]) == 1 && len(parts[1]) == 1 &&
		isAlpha(parts[0][0]) && isAlpha(parts[1][0]) {
		lo, hi := int(parts[0][0]), int(parts[1][0])
		var out []string
		if lo <= hi {
			for v := lo; v <= hi; v += step {
				out = append(out, string(rune(v)))
			}
		} else {
			for v := lo; v >= hi; v -= step {
				out = append(out, string(rune(v)))
			}
		}
		return out, true
	}
	return nil, false
}

func isIntText(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' || s[0] == '+' {
		i++
	}
	if i >= len(s) {
		return false
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
func isAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func padInt(v, width int) string {
	if width == 0 {
		return strconv.Itoa(v)
	}
	if v < 0 {
		return fmt.Sprintf("-%0*d", width-1, -v)
	}
	return fmt.Sprintf("%0*d", width, v)
}

// ---------- glob ----------

// globField is one expanded field plus whether it carries an
// unquoted pathname pattern. pattern keeps quoted glob chars
// escaped so they match literally.
type globField struct {
	text    string
	pattern string
	glob    bool
}

// globExpand applies pathname expansion to one field. returns
// the resulting words and whether failglob fired.
func (sh *shell) globExpand(f globField) ([]string, bool) {
	if !f.glob || sh.opts.noglob {
		return []string{f.text}, false
	}
	matches := sh.globMatch(f.pattern)
	if len(matches) == 0 {
		if sh.shoptOn("failglob") {
			return nil, true
		}
		if sh.shoptOn("nullglob") {
			return nil, false
		}
		return []string{f.text}, false
	}
	sort.Strings(matches)
	return matches, false
}

// globMatch walks the filesystem component by component.
func (sh *shell) globMatch(pattern string) []string {
	// split into directory prefix + components, preserving a
	// leading / and trailing / (directories only)
	trailingSlash := strings.HasSuffix(pattern, "/") && len(pattern) > 1
	pat := strings.TrimSuffix(pattern, "/")
	absolute := strings.HasPrefix(pat, "/")
	comps := strings.Split(strings.TrimPrefix(pat, "/"), "/")
	type cand struct{ path string } // path as displayed
	var cands []cand
	if absolute {
		cands = []cand{{"/"}}
	} else {
		cands = []cand{{""}}
	}
	for ci, comp := range comps {
		last := ci == len(comps)-1
		var next []cand
		seen := map[string]bool{}
		add := func(p string) {
			if !seen[p] {
				seen[p] = true
				next = append(next, cand{p})
			}
		}
		for _, c := range cands {
			if comp == "**" && sh.shoptOn("globstar") {
				// ** matches zero or more directories; as the
				// final component it matches everything below
				// (bash: ** alone lists files and dirs, not
				// dotfiles unless dotglob)
				base := c.path
				if last {
					for _, p := range sh.globStarAll(base) {
						add(p)
					}
					if base != "" && base != "/" {
						add(strings.TrimSuffix(base, "/"))
					}
				} else {
					add(base) // zero directories
					for _, d := range sh.globStarDirs(base) {
						add(d)
					}
				}
				continue
			}
			if !hasGlobMeta(comp, sh.shoptOn("extglob")) {
				p := joinDisplay(c.path, unescapeGlob(comp))
				if _, err := os.Lstat(fsPath(p)); err == nil {
					add(p)
				}
				continue
			}
			dir := fsPath(c.path)
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			// . and .. are candidates only for dot patterns
			// when globskipdots is off
			names := []string{}
			if strings.HasPrefix(comp, ".") && !sh.shoptOn("globskipdots") {
				names = append(names, ".", "..")
			}
			for _, e := range entries {
				names = append(names, e.Name())
			}
			for _, name := range names {
				if strings.HasPrefix(name, ".") && !strings.HasPrefix(comp, ".") && !sh.shoptOn("dotglob") {
					continue
				}
				if sh.matchComponent(comp, name) {
					add(joinDisplay(c.path, name))
				}
			}
		}
		cands = next
		if len(cands) == 0 {
			return nil
		}
	}
	var out []string
	for _, c := range cands {
		p := c.path
		if p == "" {
			continue
		}
		if trailingSlash {
			info, err := os.Stat(fsPath(p))
			if err != nil || !info.IsDir() {
				continue
			}
			p += "/"
		}
		out = append(out, p)
	}
	return out
}

func joinDisplay(dir, name string) string {
	if dir == "" {
		return name
	}
	if dir == "/" {
		return "/" + name
	}
	return strings.TrimSuffix(dir, "/") + "/" + name
}
func fsPath(display string) string {
	if display == "" {
		return "."
	}
	return display
}

// globStarDirs: base itself handled by caller; all subdirectories
// recursively (dotdirs only with dotglob).
func (sh *shell) globStarDirs(base string) []string {
	var out []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 64 {
			return
		}
		entries, err := os.ReadDir(fsPath(dir))
		if err != nil {
			return
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") && !sh.shoptOn("dotglob") {
				continue
			}
			p := joinDisplay(dir, e.Name())
			info, err := os.Stat(fsPath(p))
			if err == nil && info.IsDir() {
				out = append(out, p)
				walk(p, depth+1)
			}
		}
	}
	walk(base, 0)
	return out
}

// globStarAll: every file and directory below base, recursively.
func (sh *shell) globStarAll(base string) []string {
	var out []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 64 {
			return
		}
		entries, err := os.ReadDir(fsPath(dir))
		if err != nil {
			return
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") && !sh.shoptOn("dotglob") {
				continue
			}
			p := joinDisplay(dir, e.Name())
			out = append(out, p)
			if info, err := os.Stat(fsPath(p)); err == nil && info.IsDir() {
				walk(p, depth+1)
			}
		}
	}
	walk(base, 0)
	return out
}

func hasGlobMeta(comp string, extglob bool) bool {
	for i := 0; i < len(comp); i++ {
		switch comp[i] {
		case '\\':
			i++
		case '*', '?', '[':
			return true
		case '@', '+', '!':
			if extglob && i+1 < len(comp) && comp[i+1] == '(' {
				return true
			}
		}
	}
	return false
}

func unescapeGlob(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// matchComponent matches one path component (or a case pattern)
// against a glob pattern with extglob support. nocaseglob /
// nocasematch fold case per the caller-visible shopts.
func (sh *shell) matchComponent(pattern, name string) bool {
	if sh.negGlobReject(pattern, name) {
		return false
	}
	if sh.shoptOn("extglob") && strings.HasPrefix(pattern, "!(") &&
		strings.HasSuffix(pattern, ")") &&
		matchingParen(pattern, 1) == len(pattern)-1 {
		return true // whole-component negation, not rejected above
	}
	// embedded !(...) with literal/glob prefix or suffix, e.g.
	// *.!(txt): split around the group, the middle span must
	// not match the negated alternatives
	if sh.shoptOn("extglob") {
		if i := strings.Index(pattern, "!("); i > 0 || (i == 0 && !strings.HasSuffix(pattern, ")")) {
			if j := matchingParen(pattern, i+1); j > 0 {
				prefix, inner, suffix := pattern[:i], pattern[i+2:j], pattern[j+1:]
				for a := 0; a <= len(name); a++ {
					if prefix != "" && !sh.matchComponent(prefix, name[:a]) {
						continue
					}
					for b := a; b <= len(name); b++ {
						if suffix != "" && !sh.matchComponent(suffix, name[b:]) {
							continue
						}
						if suffix == "" && b != len(name) {
							continue
						}
						neg := false
						for _, alt := range splitExtglobAlts(inner) {
							if sh.matchComponent(alt, name[a:b]) {
								neg = true
							}
						}
						if !neg {
							return true
						}
					}
				}
				return false
			}
		}
	}
	re, err := globRegex(pattern, sh.shoptOn("extglob"))
	if err != nil {
		return pattern == name
	}
	if sh.shoptOn("nocaseglob") || sh.shoptOn("nocasematch") {
		re = "(?i)" + re
	}
	matched, err := regexp.MatchString("^"+re+"$", name)
	return err == nil && matched
}

// globRegex converts a glob pattern to a regex body. slash is an
// ordinary char here (components are matched separately; case
// patterns may contain / and * matches it in bash case).
func globRegex(pat string, extglob bool) (string, error) {
	var b strings.Builder
	for i := 0; i < len(pat); i++ {
		c := pat[i]
		switch {
		case c == '\\' && i+1 < len(pat):
			i++
			b.WriteString(regexp.QuoteMeta(string(pat[i])))
		case c == '*':
			if extglob && i+1 < len(pat) && pat[i+1] == '(' {
				inner, n, err := extglobGroup(pat[i+2:], extglob)
				if err != nil {
					return "", err
				}
				b.WriteString("(?:" + inner + ")*")
				i += 1 + n
			} else {
				b.WriteString(".*")
			}
		case c == '?':
			if extglob && i+1 < len(pat) && pat[i+1] == '(' {
				inner, n, err := extglobGroup(pat[i+2:], extglob)
				if err != nil {
					return "", err
				}
				b.WriteString("(?:" + inner + ")?")
				i += 1 + n
			} else {
				b.WriteString(".")
			}
		case extglob && (c == '@' || c == '+' || c == '!') && i+1 < len(pat) && pat[i+1] == '(':
			inner, n, err := extglobGroup(pat[i+2:], extglob)
			if err != nil {
				return "", err
			}
			switch c {
			case '@':
				b.WriteString("(?:" + inner + ")")
			case '+':
				b.WriteString("(?:" + inner + ")+")
			case '!':
				// !(pat) matches anything except pat: negative
				// lookahead is unavailable in RE2, so this is
				// handled by matchComponentExtglobNeg below via
				// a sentinel the caller never sees... instead
				// encode as a group checked in matchComponent.
				b.WriteString("\x00!(" + inner + ")\x00")
			}
			i += 1 + n
		case c == '[':
			// character class, with [!...] negation and [:alpha:]
			j := i + 1
			if j < len(pat) && (pat[j] == '!' || pat[j] == '^') {
				j++
			}
			if j < len(pat) && pat[j] == ']' {
				j++
			}
			for j < len(pat) && pat[j] != ']' {
				if pat[j] == '[' && j+1 < len(pat) && pat[j+1] == ':' {
					if k := strings.Index(pat[j:], ":]"); k >= 0 {
						j += k + 2
						continue
					}
				}
				j++
			}
			if j >= len(pat) {
				b.WriteString(regexp.QuoteMeta("["))
				break
			}
			class := pat[i+1 : j]
			neg := false
			if strings.HasPrefix(class, "!") || strings.HasPrefix(class, "^") {
				neg = true
				class = class[1:]
			}
			class = posixClasses(class)
			b.WriteString("[")
			if neg {
				b.WriteString("^")
			}
			b.WriteString(class)
			b.WriteString("]")
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String(), nil
}

func posixClasses(class string) string {
	repl := map[string]string{
		"[:alpha:]": "a-zA-Z", "[:digit:]": "0-9", "[:alnum:]": "a-zA-Z0-9",
		"[:space:]": `\s`, "[:upper:]": "A-Z", "[:lower:]": "a-z",
		"[:xdigit:]": "0-9a-fA-F", "[:punct:]": `!-/:-@\[-` + "`" + `{-~`,
		"[:blank:]": " \t", "[:cntrl:]": `\x00-\x1f\x7f`,
		"[:graph:]": "!-~", "[:print:]": " -~",
	}
	for k, v := range repl {
		class = strings.ReplaceAll(class, k, v)
	}
	return class
}

// extglobGroup parses pat|pat|... up to the matching ), returns
// the regex alternation and bytes consumed including the ).
func extglobGroup(s string, extglob bool) (string, int, error) {
	depth := 1
	var alts []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				alts = append(alts, s[start:i])
				var parts []string
				for _, alt := range alts {
					re, err := globRegex(alt, extglob)
					if err != nil {
						return "", 0, err
					}
					parts = append(parts, re)
				}
				return strings.Join(parts, "|"), i + 1, nil
			}
		case '|':
			if depth == 1 {
				alts = append(alts, s[start:i])
				start = i + 1
			}
		}
	}
	return "", 0, fmt.Errorf("unterminated extglob group")
}

// matchPattern is the case-statement matcher: * crosses /, and
// !(...) negation is honored by checking the inner pattern
// separately when the whole pattern is a negation group.
func (sh *shell) matchPattern(pattern, subject string) bool {
	if sh.shoptOn("extglob") && strings.Contains(pattern, "!(") {
		return sh.matchComponent(pattern, subject)
	}
	if sh.shoptOn("extglob") && strings.HasPrefix(pattern, "!(") && strings.HasSuffix(pattern, ")") {
		inner := pattern[2 : len(pattern)-1]
		for _, alt := range splitExtglobAlts(inner) {
			if sh.matchPattern(alt, subject) {
				return false
			}
		}
		return true
	}
	re, err := globRegex(pattern, sh.shoptOn("extglob"))
	if err != nil {
		return pattern == subject
	}
	if strings.Contains(re, "\x00!(") {
		// embedded !(...) inside a larger pattern: expand by
		// trying the regex with the group as .* and then
		// rejecting subjects whose corresponding span matches
		// the inner pattern is not well-defined in RE2; fall
		// back to .* semantics and document via tests. the
		// common whole-pattern and suffix forms are handled
		// by the glob walker candidate check below.
		re = stripNegGroups(re)
	}
	if sh.shoptOn("nocasematch") {
		re = "(?i)" + re
	}
	matched, err := regexp.MatchString("(?s)^"+re+"$", subject)
	return err == nil && matched
}

func splitExtglobAlts(s string) []string {
	depth := 0
	var alts []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
		case '|':
			if depth == 0 {
				alts = append(alts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(alts, s[start:])
}

func stripNegGroups(re string) string {
	for {
		i := strings.Index(re, "\x00!(")
		if i < 0 {
			return re
		}
		j := strings.Index(re[i:], ")\x00")
		if j < 0 {
			return re
		}
		re = re[:i] + ".*" + re[i+j+2:]
	}
}

// negGlobReject: for pathname candidates, a component pattern
// containing !(...) must reject names matching the negated
// alternative in the corresponding position. handled for the
// whole-component form !(pat) and prefix/suffix-free forms by
// matchComponent checking before regex matching.
func (sh *shell) negGlobReject(pattern, name string) bool {
	if !sh.shoptOn("extglob") {
		return false
	}
	if strings.HasPrefix(pattern, "!(") && strings.HasSuffix(pattern, ")") {
		inner := pattern[2 : len(pattern)-1]
		for _, alt := range splitExtglobAlts(inner) {
			if sh.matchComponent(alt, name) {
				return true
			}
		}
	}
	return false
}

func matchingParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

var _ = filepath.Glob // filepath kept for callers in posix.go

// expandWordPattern expands a case pattern: variables and quotes
// resolve, unquoted glob chars stay patterns, quoted glob chars
// are escaped to match literally.
func (sh *shell) expandWordPattern(raw string) string {
	fields := sh.expandVariant(raw, false)
	if len(fields) == 0 {
		return ""
	}
	return fields[0].pattern
}
