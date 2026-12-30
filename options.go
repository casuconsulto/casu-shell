package main

// cash phases 1-2 (docs/cash.md section 2): one shared options
// struct for invocation flags and the set builtin, shopt surface,
// $- / set -o / set +o, errexit/nounset/pipefail semantics helpers,
// bash argument parity invocation parsing.
//
// dispositions, per spec table:
//   implement: everything with execution semantics cash can honor
//   no-op documented: notify(-b, job notices are monitor's job here),
//     hashall(-h, hash table kept but lookup is never cached),
//     histexpand(-H, no ! history expansion), emacs/vi/history/nolog,
//     --noediting, --debug, cosmetic/completion shopt names
//   refuse exit 2 naming the flag: --restricted/-r, --debugger,
//     --pretty-print, unknown flags/options/shopt names at invocation

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

type shellOptions struct {
	allexport           bool // -a
	notify              bool // -b (no-op documented; monitor prints notices)
	errexit             bool // -e
	noglob              bool // -f
	hashall             bool // -h (no-op documented)
	keyword             bool // -k
	monitor             bool // -m
	noexec              bool // -n
	privileged          bool // -p
	onecmd              bool // -t
	nounset             bool // -u
	verbose             bool // -v
	xtrace              bool // -x
	braceexpand         bool // -B
	noclobber           bool // -C
	errtrace            bool // -E
	histexpand          bool // -H (no-op documented)
	physical            bool // -P
	functrace           bool // -T
	pipefail            bool // -o pipefail
	posix               bool // -o posix / --posix
	emacs               bool // -o emacs (no-op documented)
	vi                  bool // -o vi (no-op documented)
	history             bool // -o history (no-op documented)
	ignoreeof           bool // -o ignoreeof
	interactiveComments bool // -o interactive-comments
	nolog               bool // -o nolog (no-op, bash ignores it too)
}

func defaultOptions() shellOptions {
	return shellOptions{
		braceexpand:         true,
		hashall:             true,
		interactiveComments: true,
	}
}

// optionDef binds a short flag (0 = none) and -o name to a field.
type optionDef struct {
	flag byte
	name string
	get  func(*shellOptions) bool
	set  func(*shellOptions, bool)
}

var optionDefs = []optionDef{
	{'a', "allexport", func(o *shellOptions) bool { return o.allexport }, func(o *shellOptions, v bool) { o.allexport = v }},
	{'B', "braceexpand", func(o *shellOptions) bool { return o.braceexpand }, func(o *shellOptions, v bool) { o.braceexpand = v }},
	{'e', "errexit", func(o *shellOptions) bool { return o.errexit }, func(o *shellOptions, v bool) { o.errexit = v }},
	{'E', "errtrace", func(o *shellOptions) bool { return o.errtrace }, func(o *shellOptions, v bool) { o.errtrace = v }},
	{'T', "functrace", func(o *shellOptions) bool { return o.functrace }, func(o *shellOptions, v bool) { o.functrace = v }},
	{'h', "hashall", func(o *shellOptions) bool { return o.hashall }, func(o *shellOptions, v bool) { o.hashall = v }},
	{'H', "histexpand", func(o *shellOptions) bool { return o.histexpand }, func(o *shellOptions, v bool) { o.histexpand = v }},
	{0, "history", func(o *shellOptions) bool { return o.history }, func(o *shellOptions, v bool) { o.history = v }},
	{0, "ignoreeof", func(o *shellOptions) bool { return o.ignoreeof }, func(o *shellOptions, v bool) { o.ignoreeof = v }},
	{0, "interactive-comments", func(o *shellOptions) bool { return o.interactiveComments }, func(o *shellOptions, v bool) { o.interactiveComments = v }},
	{'k', "keyword", func(o *shellOptions) bool { return o.keyword }, func(o *shellOptions, v bool) { o.keyword = v }},
	{'m', "monitor", func(o *shellOptions) bool { return o.monitor }, func(o *shellOptions, v bool) { o.monitor = v }},
	{'C', "noclobber", func(o *shellOptions) bool { return o.noclobber }, func(o *shellOptions, v bool) { o.noclobber = v }},
	{'n', "noexec", func(o *shellOptions) bool { return o.noexec }, func(o *shellOptions, v bool) { o.noexec = v }},
	{'f', "noglob", func(o *shellOptions) bool { return o.noglob }, func(o *shellOptions, v bool) { o.noglob = v }},
	{0, "nolog", func(o *shellOptions) bool { return o.nolog }, func(o *shellOptions, v bool) { o.nolog = v }},
	{'b', "notify", func(o *shellOptions) bool { return o.notify }, func(o *shellOptions, v bool) { o.notify = v }},
	{'u', "nounset", func(o *shellOptions) bool { return o.nounset }, func(o *shellOptions, v bool) { o.nounset = v }},
	{'t', "onecmd", func(o *shellOptions) bool { return o.onecmd }, func(o *shellOptions, v bool) { o.onecmd = v }},
	{'P', "physical", func(o *shellOptions) bool { return o.physical }, func(o *shellOptions, v bool) { o.physical = v }},
	{0, "pipefail", func(o *shellOptions) bool { return o.pipefail }, func(o *shellOptions, v bool) { o.pipefail = v }},
	{0, "posix", func(o *shellOptions) bool { return o.posix }, func(o *shellOptions, v bool) { o.posix = v }},
	{'p', "privileged", func(o *shellOptions) bool { return o.privileged }, func(o *shellOptions, v bool) { o.privileged = v }},
	{'v', "verbose", func(o *shellOptions) bool { return o.verbose }, func(o *shellOptions, v bool) { o.verbose = v }},
	{'x', "xtrace", func(o *shellOptions) bool { return o.xtrace }, func(o *shellOptions, v bool) { o.xtrace = v }},
	{0, "emacs", func(o *shellOptions) bool { return o.emacs }, func(o *shellOptions, v bool) { o.emacs = v }},
	{0, "vi", func(o *shellOptions) bool { return o.vi }, func(o *shellOptions, v bool) { o.vi = v }},
}

func optionByFlag(c byte) *optionDef {
	for i := range optionDefs {
		if optionDefs[i].flag == c && c != 0 {
			return &optionDefs[i]
		}
	}
	return nil
}
func optionByName(name string) *optionDef {
	for i := range optionDefs {
		if optionDefs[i].name == name {
			return &optionDefs[i]
		}
	}
	return nil
}

// sortedOptionDefs: set -o listing order is alphabetical (bash).
func sortedOptionDefs() []optionDef {
	out := append([]optionDef(nil), optionDefs...)
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// setOption applies one option, with side effects (emacs/vi
// exclusion, privileged drop, interactive-comments shopt sync).
func (sh *shell) setOption(def *optionDef, on bool) {
	sh.ensureInit()
	def.set(&sh.opts, on)
	switch def.name {
	case "emacs":
		if on {
			sh.opts.vi = false
		}
	case "vi":
		if on {
			sh.opts.emacs = false
		}
	case "interactive-comments":
		sh.shopts["interactive_comments"] = on
	case "privileged":
		if !on {
			// turning privileged off resets euid/egid to the real
			// ids where permitted (bash); failure is silent here
			// because cash normally runs with euid == uid.
			syscall.Seteuid(os.Getuid())
			syscall.Setegid(os.Getgid())
		}
	}
}

// flagString is $- : bash order abefhikmnptuvxBCEHPT, then the
// invocation-mode letter (c for -c, s for stdin/-s) last.
func (sh *shell) flagString() string {
	sh.ensureInit()
	var b strings.Builder
	for _, c := range []byte("abefhikmnptuvxBCEHPT") {
		if c == 'i' {
			if sh.interactive {
				b.WriteByte('i')
			}
			continue
		}
		if def := optionByFlag(c); def != nil && def.get(&sh.opts) {
			b.WriteByte(c)
		}
	}
	switch sh.sourceKind {
	case "c":
		b.WriteByte('c')
	case "stdin":
		b.WriteByte('s')
	}
	return b.String()
}

// shellOptsVar is $SHELLOPTS (colon-joined enabled -o names).
func (sh *shell) shellOptsVar() string {
	sh.ensureInit()
	var names []string
	for _, def := range sortedOptionDefs() {
		if def.get(&sh.opts) {
			names = append(names, def.name)
		}
	}
	return strings.Join(names, ":")
}

// bashOptsVar is $BASHOPTS (colon-joined enabled shopt names).
func (sh *shell) bashOptsVar() string {
	sh.ensureInit()
	var names []string
	for _, name := range shoptNames {
		if sh.shopts[name] {
			names = append(names, name)
		}
	}
	return strings.Join(names, ":")
}

// importShellOpts applies inherited SHELLOPTS/BASHOPTS (bash does
// this for child shells), before invocation flags override.
func (sh *shell) importShellOpts() {
	sh.ensureInit()
	for _, name := range strings.Split(os.Getenv("SHELLOPTS"), ":") {
		if def := optionByName(name); def != nil {
			def.set(&sh.opts, true)
		}
	}
	for _, name := range strings.Split(os.Getenv("BASHOPTS"), ":") {
		if _, ok := sh.shopts[name]; ok {
			sh.shopts[name] = true
		}
	}
	if sh.shopts["interactive_comments"] {
		sh.opts.interactiveComments = true
	}
}

// ---------- shopt ----------

// shoptNames/defaults: bash 5.2 list. semantics implemented for
// nullglob, failglob, dotglob, globstar, nocaseglob, extglob,
// expand_aliases, inherit_errexit, lastpipe, execfail,
// interactive_comments (syncs set -o), sourcepath, xpg_echo,
// nocasematch, autocd (interactive), globskipdots, promptvars,
// login_shell/restricted_shell (read-only reflection). the rest
// are cosmetic/completion/history: accepted, listed, no-op
// documented in --help.
var shoptDefaults = map[string]bool{
	"autocd": false, "assoc_expand_once": false, "cdable_vars": false,
	"cdspell": false, "checkhash": false, "checkjobs": false,
	"checkwinsize": true, "cmdhist": true, "compat31": false,
	"compat32": false, "compat40": false, "compat41": false,
	"compat42": false, "compat43": false, "compat44": false,
	"complete_fullquote": true, "direxpand": false, "dirspell": false,
	"dotglob": false, "execfail": false, "expand_aliases": false,
	"extdebug": false, "extglob": false, "extquote": true,
	"failglob": false, "force_fignore": true, "globasciiranges": true,
	"globskipdots": true, "globstar": false, "gnu_errfmt": false,
	"histappend": false, "histreedit": false, "histverify": false,
	"hostcomplete": true, "huponexit": false, "inherit_errexit": false,
	"interactive_comments": true, "lastpipe": false, "lithist": false,
	"localvar_inherit": false, "localvar_unset": false,
	"login_shell": false, "mailwarn": false,
	"no_empty_cmd_completion": false, "nocaseglob": false,
	"nocasematch": false, "noexpand_translation": false,
	"nullglob": false, "patsub_replacement": true, "progcomp": true,
	"progcomp_alias": false, "promptvars": true,
	"restricted_shell": false, "shift_verbose": false,
	"sourcepath": true, "varredir_close": false, "xpg_echo": false,
}

var shoptNames = func() []string {
	names := make([]string, 0, len(shoptDefaults))
	for n := range shoptDefaults {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}()

func (sh *shell) shoptOn(name string) bool {
	sh.ensureInit()
	if name == "login_shell" {
		return sh.login
	}
	if name == "restricted_shell" {
		return false // restricted mode refuses at invocation
	}
	return sh.shopts[name]
}

// setShopt returns error text for unknown/read-only names.
func (sh *shell) setShopt(name string, on bool) string {
	sh.ensureInit()
	if name == "login_shell" || name == "restricted_shell" {
		return fmt.Sprintf("shopt: %s: cannot change", name)
	}
	if _, ok := sh.shopts[name]; !ok {
		return fmt.Sprintf("shopt: %s: invalid shell option name", name)
	}
	sh.shopts[name] = on
	if name == "interactive_comments" {
		sh.opts.interactiveComments = on
	}
	return ""
}

// shoptBuiltin: shopt [-pqsu] [-o] [name...]
func (sh *shell) shoptBuiltin(args []string) (value, int) {
	sh.ensureInit()
	printCmd, quiet, setMode, unsetMode, optMode := false, false, false, false, false
	var names []string
	for _, a := range args {
		if len(names) == 0 && strings.HasPrefix(a, "-") && a != "-" {
			for i := 1; i < len(a); i++ {
				switch a[i] {
				case 'p':
					printCmd = true
				case 'q':
					quiet = true
				case 's':
					setMode = true
				case 'u':
					unsetMode = true
				case 'o':
					optMode = true
				default:
					fmt.Fprintf(sh.stderr, "shopt: -%c: invalid option\n", a[i])
					return value{nil, "", "text"}, 2
				}
			}
			continue
		}
		names = append(names, a)
	}
	// -o restricts to set -o options
	if optMode {
		return sh.shoptOptMode(names, printCmd, quiet, setMode, unsetMode)
	}
	if len(names) == 0 {
		var b strings.Builder
		for _, name := range shoptNames {
			on := sh.shoptOn(name)
			if setMode && !on {
				continue
			}
			if unsetMode && on {
				continue
			}
			if printCmd {
				verb := "-u"
				if on {
					verb = "-s"
				}
				fmt.Fprintf(&b, "shopt %s %s\n", verb, name)
			} else {
				state := "off"
				if on {
					state = "on"
				}
				fmt.Fprintf(&b, "%-15s\t%s\n", name, state)
			}
		}
		return value{nil, b.String(), "text"}, 0
	}
	code := 0
	var b strings.Builder
	for _, name := range names {
		if _, ok := sh.shopts[name]; !ok {
			fmt.Fprintf(sh.stderr, "shopt: %s: invalid shell option name\n", name)
			code = 1
			continue
		}
		if setMode || unsetMode {
			if errText := sh.setShopt(name, setMode); errText != "" {
				fmt.Fprintln(sh.stderr, errText)
				code = 1
			}
			continue
		}
		on := sh.shoptOn(name)
		if !on {
			code = 1
		}
		if quiet {
			continue
		}
		if printCmd {
			verb := "-u"
			if on {
				verb = "-s"
			}
			fmt.Fprintf(&b, "shopt %s %s\n", verb, name)
		} else {
			state := "off"
			if on {
				state = "on"
			}
			fmt.Fprintf(&b, "%-15s\t%s\n", name, state)
		}
	}
	return value{nil, b.String(), "text"}, code
}

func (sh *shell) shoptOptMode(names []string, printCmd, quiet, setMode, unsetMode bool) (value, int) {
	if len(names) == 0 {
		var b strings.Builder
		for _, def := range sortedOptionDefs() {
			on := def.get(&sh.opts)
			if setMode && !on {
				continue
			}
			if unsetMode && on {
				continue
			}
			if printCmd {
				sign := "+"
				if on {
					sign = "-"
				}
				fmt.Fprintf(&b, "set %so %s\n", sign, def.name)
			} else {
				state := "off"
				if on {
					state = "on"
				}
				fmt.Fprintf(&b, "%-15s\t%s\n", def.name, state)
			}
		}
		return value{nil, b.String(), "text"}, 0
	}
	code := 0
	var b strings.Builder
	for _, name := range names {
		def := optionByName(name)
		if def == nil {
			fmt.Fprintf(sh.stderr, "shopt: %s: invalid shell option name\n", name)
			code = 1
			continue
		}
		if setMode || unsetMode {
			sh.setOption(def, setMode)
			continue
		}
		on := def.get(&sh.opts)
		if !on {
			code = 1
		}
		if quiet {
			continue
		}
		if printCmd {
			sign := "+"
			if on {
				sign = "-"
			}
			fmt.Fprintf(&b, "set %so %s\n", sign, def.name)
		} else {
			state := "off"
			if on {
				state = "on"
			}
			fmt.Fprintf(&b, "%-15s\t%s\n", def.name, state)
		}
	}
	return value{nil, b.String(), "text"}, code
}

// ---------- set builtin ----------

const setUsage = "set: usage: set [-abefhkmnptuvxBCEHPT] [-o option-name] [--] [-] [arg ...]"

// setBuiltin: shared option parsing with invocation. no args:
// print variables (bash prints vars + functions). -o/+o with no
// name lists. -- ends options, rest positional. a bare - is
// accepted and ignored (bash: turns off -v/-x; verified $- kept
// hBc with neither set — cash matches by clearing verbose/xtrace).
// first non-option arg: rest are positional params.
func (sh *shell) setBuiltin(args []string) (value, int) {
	sh.ensureInit()
	if len(args) == 0 {
		var b strings.Builder
		seen := map[string]bool{}
		var names []string
		for k := range sh.vars {
			seen[k] = true
			names = append(names, k)
		}
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if !seen[k] && validName(k) {
				seen[k] = true
				names = append(names, k)
			}
		}
		sort.Strings(names)
		for _, k := range names {
			fmt.Fprintf(&b, "%s=%s\n", k, shellQuote(sh.varGetRaw(k)))
		}
		return value{nil, b.String(), "text"}, 0
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			sh.positional = append([]string(nil), args[i+1:]...)
			return value{nil, "", "text"}, 0
		case a == "-":
			sh.opts.verbose = false
			sh.opts.xtrace = false
			// bash: following args are positional
			if i+1 < len(args) {
				sh.positional = append([]string(nil), args[i+1:]...)
				return value{nil, "", "text"}, 0
			}
		case len(a) >= 2 && (a[0] == '-' || a[0] == '+'):
			on := a[0] == '-'
			for j := 1; j < len(a); j++ {
				c := a[j]
				if c == 'o' {
					// -o name: name is the next arg, even when
					// more flag chars follow o in this arg
					// (bash -eox pipefail). no next arg: list.
					if i+1 >= len(args) {
						return value{nil, sh.listOptions(on), "text"}, 0
					}
					i++
					def := optionByName(args[i])
					if def == nil {
						fmt.Fprintf(sh.stderr, "set: %s: invalid option name\n", args[i])
						return value{nil, "", "text"}, 2
					}
					sh.setOption(def, on)
					continue
				}
				def := optionByFlag(c)
				if def == nil {
					fmt.Fprintf(sh.stderr, "set: -%c: invalid option\n%s\n", c, setUsage)
					return value{nil, "", "text"}, 2
				}
				sh.setOption(def, on)
			}
		default:
			sh.positional = append([]string(nil), args[i:]...)
			return value{nil, "", "text"}, 0
		}
	}
	return value{nil, "", "text"}, 0
}

// listOptions: set -o (on=true) lists name+on/off; set +o lists
// them as set commands. alphabetical, bash format.
func (sh *shell) listOptions(human bool) string {
	var b strings.Builder
	for _, def := range sortedOptionDefs() {
		on := def.get(&sh.opts)
		if human {
			state := "off"
			if on {
				state = "on"
			}
			fmt.Fprintf(&b, "%-15s\t%s\n", def.name, state)
		} else {
			sign := "+"
			if on {
				sign = "-"
			}
			fmt.Fprintf(&b, "set %so %s\n", sign, def.name)
		}
	}
	return b.String()
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("_@%+=:,./-", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ---------- errexit / ERR trap ----------

// afterCommand evaluates errexit + ERR trap for one completed
// command at a list-item level. exempt contexts (condition,
// &&/|| non-final, ! negation) suppress both, as bash; a function
// called from an exempt context inherits the suppression through
// exemptDepth. interactive-loop commands never exit the shell.
func (sh *shell) afterCommand(code int) {
	if sh.suppressAfter {
		// failure came from a &&/|| non-final operand or a
		// !-negated pipeline: bash errexit/ERR exception
		sh.suppressAfter = false
		return
	}
	if code == 0 || sh.exemptDepth > 0 || sh.inTrap > 0 {
		return
	}
	if sh.breakFlag || sh.continueFlag || sh.returnFlag || sh.exitFlag {
		return
	}
	sh.ensureInit()
	if trapCmd, ok := sh.traps["ERR"]; ok && trapCmd != "" {
		if sh.opts.errtrace || sh.trapDepth == 0 {
			sh.fireTrapCmd(trapCmd, code)
		}
	}
	if sh.opts.errexit && !sh.inInteractiveLoop {
		sh.exitFlag = true
		sh.exitCode = code
	}
}

// execAndAfter runs a node and evaluates errexit/ERR for it,
// unless it is a list (whose items already evaluated themselves).
func (sh *shell) execAndAfter(n node, in value) (value, int) {
	out, code := n.exec(sh, in)
	if _, isList := n.(*listNode); !isList {
		sh.afterCommand(code)
	}
	return out, code
}

// fireTrapCmd runs a trap command preserving $? and suppressing
// recursive trap/errexit evaluation inside it.
func (sh *shell) fireTrapCmd(cmd string, code int) {
	savedExit := sh.lastExit
	sh.lastExit = code
	sh.inTrap++
	sub := *sh
	sub.exitFlag = false
	sub.runLine(cmd)
	sh.inTrap--
	// vars/opts changes in the trap persist in bash; the copy
	// shares maps, but scalar opts/flags need copying back
	sh.opts = sub.opts
	sh.lastExit = savedExit
	if sub.exitFlag {
		sh.exitFlag = true
		sh.exitCode = sub.exitCode
	}
}

// debugTrap fires the DEBUG trap before a simple command, when
// functrace is on or we are at top level (not in a function,
// subshell, pipeline stage, or command substitution).
func (sh *shell) debugTrap() {
	sh.ensureInit()
	if sh.inTrap > 0 {
		return
	}
	cmd, ok := sh.traps["DEBUG"]
	if !ok || cmd == "" {
		return
	}
	if !sh.opts.functrace && sh.trapDepth > 0 {
		return
	}
	sh.fireTrapCmd(cmd, sh.lastExit)
}

// returnTrap fires RETURN on function return (functrace only, as
// bash) and after sourcing a file (always, as bash).
func (sh *shell) returnTrap(code int, sourced bool) {
	sh.ensureInit()
	if sh.inTrap > 0 {
		return
	}
	cmd, ok := sh.traps["RETURN"]
	if !ok || cmd == "" {
		return
	}
	if !sourced && !sh.opts.functrace {
		return
	}
	sh.fireTrapCmd(cmd, code)
}

// ---------- invocation parsing ----------

type invocation struct {
	mode        string // c | script | stdin | help | version | doctor | dump
	cmd         string // -c command
	script      string
	dump        string // strings | po
	name        string // $0 override (-c name)
	positional  []string
	login       bool
	interactive bool
	norc        bool
	noprofile   bool
	rcfile      string
	rcfileSet   bool
	stdinFlag   bool // -s or - given explicitly
}

type invocationError struct{ msg string }

func (e *invocationError) Error() string { return e.msg }

func usageText() string {
	return `usage: cash [GNU long option] [option] ...
       cash [GNU long option] [option] script-file [args...]
       cash -c command [name [args...]]
       cash -s [args...]        read commands from stdin
       cash - [args...]         read commands from stdin, args positional
       cash -- script [args...] flags after the script are positional

casu-shell binary (cash): posix-surface shell, structured-object
pipelines, every command classified/gated/recorded at invocation.
bash argument parity (docs/cash.md section 2): every argument bash
5.2 accepts is implemented, a documented no-op, or refused loudly
with exit 2 naming the flag. silent ignoring is the bug.

GNU long options:
  --login            login shell (source ~/.casu-shellrc as profile)
  --help             this text, stdout, exit 0
  --version          cash name + version, exit 0
  --noprofile        skip profile sourcing in login mode
  --norc             skip ~/.casu-shellrc in interactive mode
  --rcfile file      source file instead of ~/.casu-shellrc (interactive;
  --init-file file   missing file warns on stderr and continues)
  --posix            posix mode flag (set -o posix / $- reflect it;
                     no object enrichment, ENV sourced interactive)
  --restricted       REFUSED exit 2: restricted mode not implemented;
                     partial restricted is worse than none
  --verbose          same as -v
  --noediting        no-op: line editing is a basic scanner, nothing
                     to disable
  --debug            no-op: bash internal debug-build flag, no cash
                     equivalent build
  --debugger         REFUSED exit 2: no bashdb equivalent; silently
                     skipping a debugger request misleads
  --dump-strings     print $"..." strings from -c/script/stdin, exit 0,
  --dump-po-strings  do not execute (po form: msgid blocks)
  --pretty-print     REFUSED exit 2: no AST printer yet; silent wrong
                     output is the failure mode
  --doctor           casu extension: install/binary/shells checks

shell options (invocation and set builtin, -/+ forms, combined):
  -abefhkmnptuvxBCEHPT, -o name, +o name
  -a allexport   created/modified vars auto-exported
  -b notify      no-op documented: job notices print under monitor
  -e errexit     exit on failing command, bash exceptions apply
  -f noglob      disable pathname expansion
  -h hashall     no-op documented: hash table kept, lookup uncached
  -k keyword     assignment args anywhere go in command environment
  -m monitor     job control messages (no process groups/tty handoff)
  -n noexec      parse only, syntax errors still reported
  -p privileged  ignore ENV, no function import; +p resets euid/egid
  -t onecmd      exit after one command (script/stdin)
  -u nounset     unset variable expansion is an error
  -v verbose     print input lines as read, to stderr
  -x xtrace      trace commands to stderr (PS4, default "+ ")
  -B braceexpand {a,b} {1..10} expansion (on by default)
  -C noclobber   > refuses to overwrite existing files, >| overrides
  -E errtrace    ERR trap inherited by functions/subshells
  -H histexpand  no-op documented: no ! history expansion
  -P physical    cd/pwd do not resolve symlinks logically
  -T functrace   DEBUG/RETURN traps inherited by functions
  -o pipefail    pipeline status is last non-zero stage
  -o posix, -o ignoreeof, -o interactive-comments: implemented
  -o emacs, -o vi, -o history, -o nolog: no-op documented
  -O shopt_name, +O shopt_name: shopt surface (shopt builtin lists);
     nullglob/failglob/dotglob/globstar/nocaseglob/extglob/
     expand_aliases/inherit_errexit/lastpipe/execfail and friends
     implemented, cosmetic/completion names no-op documented,
     unknown names refused like bash

invocation only:
  -i force interactive    -l login    -c command    -s stdin
  -r REFUSED exit 2 (same as --restricted)    -D = --dump-strings
  -V casu extension: same as --version (bash rejects -V; kept for
     existing casu tooling, documented here rather than silent)

$- reflects current flags. set -o lists options, set +o lists them
as set commands. unknown flag/option: stderr, exit 2 at invocation.
-c contract: zero stdout pollution; stderr only refusals/errors
(sole exception: orient prompt into first eligible plain
command's stdout until casu orient runs in the session; never
into pipeline/structured stdout, deferred to next plain command;
CASU_SHELL_ORIENT=0 dismisses). gate at invocation, never
mid-script.
`
}

const versionText = "cash (casu-shell) slice3"

// parseInvocation consumes bash-shaped arguments, applying shell
// options to sh as it goes. argv0Login: argv[0] had a leading -.
func parseInvocation(sh *shell, args []string, argv0Login bool) (*invocation, error) {
	sh.ensureInit()
	inv := &invocation{mode: "stdin", login: argv0Login}
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "--":
			args = args[1:]
			if len(args) == 0 {
				return inv, nil // stdin
			}
			inv.mode = "script"
			inv.script = args[0]
			inv.positional = args[1:]
			return inv, nil
		case a == "-":
			// spec form: end of options, read stdin, remaining
			// args positional. (bash 5.2 treats - as -- and the
			// next arg as a script; cash follows docs/cash.md.)
			inv.mode = "stdin"
			inv.stdinFlag = true
			inv.positional = args[1:]
			return inv, nil
		case strings.HasPrefix(a, "--"):
			consumed, err := parseLongOption(sh, inv, args)
			if err != nil {
				return nil, err
			}
			if inv.mode == "help" || inv.mode == "version" || inv.mode == "doctor" {
				return inv, nil
			}
			args = args[consumed:]
		case len(a) >= 2 && (a[0] == '-' || a[0] == '+'):
			if a == "-V" {
				inv.mode = "version"
				return inv, nil
			}
			consumed, done, err := parseShortCluster(sh, inv, args)
			if err != nil {
				return nil, err
			}
			if done {
				return inv, nil
			}
			args = args[consumed:]
		default:
			// script file; everything after it is positional,
			// including things that look like flags
			inv.mode = "script"
			inv.script = a
			inv.positional = args[1:]
			return inv, nil
		}
	}
	return inv, nil
}

func parseLongOption(sh *shell, inv *invocation, args []string) (int, error) {
	a := args[0]
	switch a {
	case "--login":
		inv.login = true
	case "--help":
		inv.mode = "help"
	case "--version":
		inv.mode = "version"
	case "--doctor":
		inv.mode = "doctor"
	case "--noprofile":
		inv.noprofile = true
	case "--norc":
		inv.norc = true
	case "--rcfile", "--init-file":
		if len(args) < 2 {
			return 0, &invocationError{fmt.Sprintf("cash: %s: option requires an argument", strings.TrimPrefix(a, "--"))}
		}
		inv.rcfile = args[1]
		inv.rcfileSet = true
		return 2, nil
	case "--posix":
		sh.setOption(optionByName("posix"), true)
	case "--verbose":
		sh.setOption(optionByName("verbose"), true)
	case "--noediting", "--debug":
		// documented no-ops (see --help)
	case "--restricted":
		return 0, &invocationError{"cash: --restricted: restricted mode not implemented, refusing rather than running unrestricted"}
	case "--debugger":
		return 0, &invocationError{"cash: --debugger: no debugger (bashdb) equivalent, refusing rather than silently skipping it"}
	case "--pretty-print":
		return 0, &invocationError{"cash: --pretty-print: no AST printer yet, refusing rather than printing wrong output"}
	case "--dump-strings":
		inv.dump = "strings"
	case "--dump-po-strings":
		inv.dump = "po"
	default:
		return 0, &invocationError{fmt.Sprintf("cash: %s: invalid option", a)}
	}
	return 1, nil
}

// parseShortCluster parses one -xyz / +xyz cluster. returns args
// consumed and done=true when the cluster settled the mode
// (-c command, -s stdin).
func parseShortCluster(sh *shell, inv *invocation, args []string) (int, bool, error) {
	a := args[0]
	on := a[0] == '-'
	consumed := 1
	for j := 1; j < len(a); j++ {
		c := a[j]
		switch {
		case c == 'c':
			// rest of the cluster is the command when it is not
			// itself a flag cluster (-cx 'cmd' vs -c'echo hi'):
			// bash treats a rest made only of flag letters as
			// more flags, anything else as the command text.
			rest := a[j+1:]
			if rest != "" && !allFlagLetters(rest) {
				inv.mode = "c"
				inv.cmd = rest
				if len(args) > 1 {
					inv.name = args[1]
					inv.positional = args[2:]
				}
				return consumed, true, nil
			}
			// flag letters after c keep parsing; command is the
			// next arg after the whole cluster
			for k := j + 1; k < len(a); k++ {
				if err := applyInvocationFlag(sh, inv, a[k], on); err != nil {
					return 0, false, err
				}
				if a[k] == 'o' || a[k] == 'O' {
					// -co name 'cmd': o consumes the next arg
					if consumed >= len(args) {
						return 0, false, &invocationError{fmt.Sprintf("cash: -%c: option requires an argument", a[k])}
					}
					if err := applyNamedOption(sh, a[k], args[consumed], on); err != nil {
						return 0, false, err
					}
					consumed++
				}
			}
			if consumed >= len(args) {
				return 0, false, &invocationError{"cash: -c: option requires an argument"}
			}
			inv.mode = "c"
			inv.cmd = args[consumed]
			rest2 := args[consumed+1:]
			if len(rest2) > 0 {
				inv.name = rest2[0]
				inv.positional = rest2[1:]
			}
			return consumed + 1, true, nil
		case c == 's':
			inv.mode = "stdin"
			inv.stdinFlag = true
			rest := args[consumed:]
			if len(rest) > 0 && rest[0] == "--" {
				rest = rest[1:]
			}
			inv.positional = rest
			return consumed, true, nil
		case c == 'o' || c == 'O':
			// name is the next arg even if flag chars follow in
			// this cluster (bash -eox pipefail). -o with no next
			// arg lists options and reads stdin (bash).
			if consumed >= len(args) {
				if c == 'o' {
					fmt.Fprint(sh.stdout, sh.listOptions(on))
					inv.mode = "stdin"
					return consumed, true, nil
				}
				return 0, false, &invocationError{"cash: -O: option requires an argument"}
			}
			if err := applyNamedOption(sh, c, args[consumed], on); err != nil {
				return 0, false, err
			}
			consumed++
		default:
			if err := applyInvocationFlag(sh, inv, c, on); err != nil {
				return 0, false, err
			}
		}
	}
	return consumed, false, nil
}

func allFlagLetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune("abefhiklmnprstuvxBCDEHPT", rune(s[i])) {
			return false
		}
	}
	return len(s) > 0
}

func applyInvocationFlag(sh *shell, inv *invocation, c byte, on bool) error {
	switch c {
	case 'i':
		inv.interactive = on
		return nil
	case 'l':
		inv.login = on
		return nil
	case 'r':
		if on {
			return &invocationError{"cash: -r: restricted mode not implemented, refusing rather than running unrestricted"}
		}
		return nil // +r: turning restricted off is a no-op here
	case 'D':
		if on {
			inv.dump = "strings"
		}
		return nil
	}
	def := optionByFlag(c)
	if def == nil {
		return &invocationError{fmt.Sprintf("cash: -%c: invalid option", c)}
	}
	sh.setOption(def, on)
	return nil
}

func applyNamedOption(sh *shell, kind byte, name string, on bool) error {
	if kind == 'o' {
		def := optionByName(name)
		if def == nil {
			return &invocationError{fmt.Sprintf("cash: %s: invalid option name", name)}
		}
		sh.setOption(def, on)
		return nil
	}
	// -O shopt_name
	if errText := sh.setShopt(name, on); errText != "" {
		return &invocationError{"cash: " + strings.TrimPrefix(errText, "shopt: ")}
	}
	return nil
}

// dumpStrings extracts $"..." literals from source. minimal by
// design: finds the literals the parser would treat as locale
// strings, prints them quoted (or as po msgid blocks), never
// executes. $" inside single quotes or comments is not a string.
func dumpStrings(src, form, sourceName string) string {
	var found []struct {
		text string
		line int
	}
	line := 1
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '\n':
			line++
		case c == '\'':
			j := strings.IndexByte(src[i+1:], '\'')
			if j < 0 {
				i = len(src)
			} else {
				line += strings.Count(src[i:i+j+2], "\n")
				i += j + 1
			}
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			i--
		case c == '$' && i+1 < len(src) && src[i+1] == '"':
			startLine := line
			var b strings.Builder
			j := i + 2
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' && j+1 < len(src) {
					b.WriteByte(src[j])
					j++
				}
				if src[j] == '\n' {
					line++
				}
				b.WriteByte(src[j])
				j++
			}
			found = append(found, struct {
				text string
				line int
			}{b.String(), startLine})
			i = j
		case c == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				if j < len(src) && src[j] == '\n' {
					line++
				}
				j++
			}
			i = j
		}
	}
	var b strings.Builder
	for _, f := range found {
		if form == "po" {
			fmt.Fprintf(&b, "#: %s:%d\nmsgid %s\nmsgstr \"\"\n", sourceName, f.line, strconv.Quote(f.text))
		} else {
			fmt.Fprintf(&b, "%s\n", strconv.Quote(f.text))
		}
	}
	return b.String()
}
