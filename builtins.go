package main

// shell builtins for cash phases 1-2: the option-adjacent ones
// (set/shopt live in options.go) plus the everyday builtins bash
// parity needs around them — cd/pwd with logical/physical modes,
// export/unset/readonly with allexport interaction, real aliases,
// hash, umask, echo/printf, type/command, source/eval, locals.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// builtinCmd dispatches builtins; ok=false means not a builtin
// (or a builtin name cash deliberately leaves to PATH).
func (sh *shell) builtinCmd(cmd *command, in value) (value, int, bool) {
	name := cmd.args[0]
	args := cmd.args[1:]
	empty := value{nil, "", "text"}
	switch name {
	case "cd":
		out, code := sh.cdBuiltin(args)
		return out, code, true
	case "pwd":
		out, code := sh.pwdBuiltin(args)
		return out, code, true
	case "dirs", "pushd", "popd":
		out, code := sh.dirsBuiltin(name, args)
		return out, code, true
	case "export":
		out, code := sh.exportBuiltin(args)
		return out, code, true
	case "readonly":
		out, code := sh.readonlyBuiltin(args)
		return out, code, true
	case "unset":
		out, code := sh.unsetBuiltin(args)
		return out, code, true
	case "local":
		out, code := sh.localBuiltin(args)
		return out, code, true
	case "declare", "typeset":
		out, code := sh.declareBuiltin(args)
		return out, code, true
	case "set":
		out, code := sh.setBuiltin(args)
		return out, code, true
	case "shopt":
		out, code := sh.shoptBuiltin(args)
		return out, code, true
	case "alias":
		out, code := sh.aliasBuiltin(args)
		return out, code, true
	case "unalias":
		out, code := sh.unaliasBuiltin(args)
		return out, code, true
	case "hash":
		out, code := sh.hashBuiltin(args)
		return out, code, true
	case "umask":
		out, code := sh.umaskBuiltin(args)
		return out, code, true
	case "echo":
		return value{nil, echoBuiltin(args, sh.shoptOn("xpg_echo")), "text"}, 0, true
	case "printf":
		out, code := sh.printfBuiltin(args)
		return out, code, true
	case "true", ":":
		return empty, 0, true
	case "false":
		return empty, 1, true
	case "break":
		return empty, sh.breakContinue(args, true), true
	case "continue":
		return empty, sh.breakContinue(args, false), true
	case "return":
		out, code := sh.returnBuiltin(args)
		return out, code, true
	case "shift":
		out, code := sh.shiftBuiltin(args)
		return out, code, true
	case "exit", "logout":
		if name == "logout" && !sh.login {
			fmt.Fprintln(sh.stderr, "logout: not login shell: use `exit'")
			return empty, 1, true
		}
		sh.exitFlag = true
		sh.exitCode = sh.lastExit
		if len(args) > 0 {
			if n, err := strconv.Atoi(args[0]); err == nil {
				sh.exitCode = n & 0xff
				if n < 0 || n > 255 {
					sh.exitCode = n % 256
					if sh.exitCode < 0 {
						sh.exitCode += 256
					}
				}
			} else {
				fmt.Fprintf(sh.stderr, "exit: %s: numeric argument required\n", args[0])
				sh.exitCode = 2
			}
		}
		return empty, sh.exitCode, true
	case "eval":
		if len(args) == 0 {
			return empty, 0, true
		}
		return empty, sh.runProgram(strings.Join(args, " "), "eval"), true
	case ".", "source":
		out, code := sh.sourceBuiltin(args)
		return out, code, true
	case "exec":
		out, code := sh.execBuiltin(cmd)
		return out, code, true
	case "command":
		out, code := sh.commandBuiltin(cmd, in)
		return out, code, true
	case "builtin":
		if len(args) == 0 {
			return empty, 0, true
		}
		sub := *cmd
		sub.args = args
		if out, code, ok := sh.builtinCmd(&sub, in); ok {
			return out, code, true
		}
		fmt.Fprintf(sh.stderr, "builtin: %s: not a shell builtin\n", args[0])
		return empty, 1, true
	case "type":
		out, code := sh.typeBuiltin(args)
		return out, code, true
	case "test", "[":
		return empty, sh.testBuiltinShell(args), true
	case "trap":
		out, code := sh.trapBuiltin(args)
		return out, code, true
	case "jobs":
		out, code := sh.jobsBuiltin(args)
		return out, code, true
	case "fg":
		out, code := sh.fgBuiltin(args)
		return out, code, true
	case "bg":
		out, code := sh.bgBuiltin(args)
		return out, code, true
	case "wait":
		out, code := sh.waitBuiltin(args)
		return out, code, true
	case "kill":
		out, code := sh.killBuiltin(args)
		return out, code, true
	case "disown":
		return empty, sh.disownBuiltin(args), true
	case "read":
		out, code := sh.readBuiltin(args, in)
		return out, code, true
	case "friction":
		out, code := sh.frictionBuiltin(args)
		return out, code, true
	case "rag":
		out, code := sh.ragBuiltin(args)
		return out, code, true
	case "help":
		out, code := sh.helpBuiltin(args)
		return out, code, true
	case "let":
		code := 1
		for _, a := range args {
			if sh.arith(a) != 0 {
				code = 0
			} else {
				code = 1
			}
		}
		if sh.expandErr != "" {
			return empty, sh.expansionFailure(), true
		}
		return empty, code, true
	case "getopts":
		return empty, sh.getoptsBuiltin(args), true
	case "enable":
		var b strings.Builder
		for _, n := range builtinNames() {
			fmt.Fprintf(&b, "enable %s\n", n)
		}
		return value{nil, b.String(), "text"}, 0, true
	case "caller":
		if sh.funcDepth > 0 {
			return value{nil, fmt.Sprintf("%d main %s\n", sh.lineno, sh.zero), "text"}, 0, true
		}
		return empty, 1, true
	case "history":
		// no history file in cash (history option is a
		// documented no-op); listing is empty, as in a fresh
		// non-interactive bash
		return empty, 0, true
	case "fc":
		fmt.Fprintln(sh.stderr, "fc: no command history in cash (history is a documented no-op)")
		return empty, 1, true
	case "times":
		return value{nil, "0m0.000s 0m0.000s\n0m0.000s 0m0.000s\n", "text"}, 0, true
	case "ulimit":
		return sh.ulimitBuiltin(args), 0, true
	case "complete", "compopt", "bind":
		// progcomp surface: no programmable completion in cash,
		// documented no-op; -p listings are empty
		return empty, 0, true
	case "compgen":
		out, code := sh.compgenBuiltin(args)
		return out, code, true
	case "suspend":
		fmt.Fprintln(sh.stderr, "suspend: cannot suspend: no job-control process groups in cash")
		return empty, 1, true
	case "count":
		n := 0
		if in.objects != nil {
			n = len(in.objects)
		} else if strings.TrimSpace(in.text) != "" {
			n = len(strings.Split(strings.TrimRight(in.text, "\n"), "\n"))
		}
		return value{[]map[string]any{{"count": n}}, "", "count"}, 0, true
	case "json":
		if in.objects != nil {
			return value{nil, marshalJSON(in.objects) + "\n", "text"}, 0, true
		}
		return in, 0, true
	case "where":
		if len(args) < 1 || in.objects == nil {
			return in, 0, true
		}
		k, v, _ := strings.Cut(args[0], "=")
		var objs []map[string]any
		for _, o := range in.objects {
			if fmt.Sprintf("%v", o[k]) == v {
				objs = append(objs, o)
			}
		}
		return value{objs, "", in.kind}, 0, true
	}
	return empty, 0, false
}

func builtinNames() []string {
	names := []string{"alias", "bg", "bind", "break", "builtin", "caller",
		"cd", "command", "compgen", "complete", "compopt", "continue",
		"declare", "dirs", "disown", "echo", "enable", "eval", "exec",
		"exit", "export", "false", "fc", "fg", "getopts", "hash",
		"help", "history", "jobs", "kill", "let", "local", "logout",
		"popd", "printf", "pushd", "pwd", "read", "readonly", "return",
		"set", "shift", "shopt", "source", "suspend", "test", "times",
		"trap", "true", "type", "typeset", "ulimit", "umask", "unalias",
		"unset", "wait", ".", ":", "["}
	sort.Strings(names)
	return names
}

// ---------- cd / pwd / dirs ----------

func (sh *shell) cdBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	physical := sh.opts.physical
	var dir string
	for _, a := range args {
		switch a {
		case "-L":
			physical = false
		case "-P":
			physical = true
		case "-e", "-@":
			// accepted, no extra semantics in cash
		case "--":
		default:
			dir = a
		}
	}
	printDir := false
	if dir == "" {
		dir = os.Getenv("HOME")
		if dir == "" {
			fmt.Fprintln(sh.stderr, "cd: HOME not set")
			return empty, 1
		}
	} else if dir == "-" {
		dir = sh.varGetRaw("OLDPWD")
		if dir == "" {
			fmt.Fprintln(sh.stderr, "cd: OLDPWD not set")
			return empty, 1
		}
		printDir = true
	}
	// CDPATH search for relative names without a slash
	target := dir
	if !filepath.IsAbs(target) && !strings.HasPrefix(target, ".") &&
		!strings.Contains(target, "/") {
		if _, err := os.Stat(target); err != nil {
			for _, base := range strings.Split(os.Getenv("CDPATH"), ":") {
				if base == "" {
					base = "."
				}
				cand := filepath.Join(base, target)
				if info, err := os.Stat(cand); err == nil && info.IsDir() {
					target = cand
					printDir = true
					break
				}
			}
			// cdable_vars: cd varname where $varname is a dir
			if sh.shoptOn("cdable_vars") {
				if v := sh.varGetRaw(target); v != "" {
					if info, err := os.Stat(v); err == nil && info.IsDir() {
						target = v
					}
				}
			}
		}
	}
	// logical target: resolve relative to logical cwd, clean
	// without resolving symlinks
	logical := target
	if !filepath.IsAbs(logical) {
		logical = filepath.Join(sh.cwdLogical, logical)
	}
	logical = filepath.Clean(logical)
	if err := os.Chdir(logical); err != nil {
		// cdspell: one-component correction, interactive bash
		// behavior, only when the shopt is on
		if sh.shoptOn("cdspell") {
			if fixed, ok := cdSpell(logical); ok {
				fmt.Fprintln(sh.stderr, fixed)
				logical = fixed
				err = os.Chdir(logical)
			}
		}
		if err != nil {
			fmt.Fprintf(sh.stderr, "cd: %s: %s\n", dir, errText(err))
			return empty, 1
		}
	}
	old := sh.cwdLogical
	newLogical := logical
	if physical {
		if resolved, err := filepath.EvalSymlinks(logical); err == nil {
			newLogical = resolved
		} else if cwd, err := os.Getwd(); err == nil {
			newLogical = cwd
		}
	}
	sh.cwdLogical = newLogical
	sh.vars["OLDPWD"] = old
	sh.exported["OLDPWD"] = true
	os.Setenv("OLDPWD", old)
	sh.vars["PWD"] = newLogical
	sh.exported["PWD"] = true
	os.Setenv("PWD", newLogical)
	if printDir {
		return value{nil, newLogical + "\n", "text"}, 0
	}
	return empty, 0
}

func cdSpell(dir string) (string, bool) {
	parent, base := filepath.Dir(dir), filepath.Base(dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() && editDistance1(base, e.Name()) {
			return filepath.Join(parent, e.Name()), true
		}
	}
	return "", false
}
func editDistance1(a, b string) bool {
	if a == b {
		return false
	}
	// transposition, one insertion/deletion/substitution
	if len(a) == len(b) {
		diff := []int{}
		for i := range a {
			if a[i] != b[i] {
				diff = append(diff, i)
			}
		}
		if len(diff) == 1 {
			return true
		}
		if len(diff) == 2 && diff[1] == diff[0]+1 &&
			a[diff[0]] == b[diff[1]] && a[diff[1]] == b[diff[0]] {
			return true
		}
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) != 1 {
		return false
	}
	i, j, skipped := 0, 0, false
	for i < len(a) && j < len(b) {
		if a[i] == b[j] {
			i++
			j++
		} else if !skipped {
			skipped = true
			j++
		} else {
			return false
		}
	}
	return true
}

func (sh *shell) pwdBuiltin(args []string) (value, int) {
	physical := sh.opts.physical
	for _, a := range args {
		switch a {
		case "-P":
			physical = true
		case "-L":
			physical = false
		default:
			fmt.Fprintf(sh.stderr, "pwd: %s: invalid option\n", a)
			return value{nil, "", "text"}, 2
		}
	}
	if physical {
		cwd, err := os.Getwd()
		if err != nil {
			return value{nil, "", "text"}, 1
		}
		if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = resolved
		}
		return value{nil, cwd + "\n", "text"}, 0
	}
	dir := sh.cwdLogical
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return value{nil, dir + "\n", "text"}, 0
}

func (sh *shell) dirsBuiltin(name string, args []string) (value, int) {
	empty := value{nil, "", "text"}
	switch name {
	case "dirs":
		if len(args) > 0 && args[0] == "-c" {
			sh.dirStack = nil
			return empty, 0
		}
		parts := append([]string{sh.cwdLogical}, sh.dirStack...)
		return value{nil, strings.Join(parts, " ") + "\n", "text"}, 0
	case "pushd":
		if len(args) == 0 {
			if len(sh.dirStack) == 0 {
				fmt.Fprintln(sh.stderr, "pushd: no other directory")
				return empty, 1
			}
			target := sh.dirStack[0]
			sh.dirStack = append([]string{sh.cwdLogical}, sh.dirStack[1:]...)
			if _, code := sh.cdBuiltin([]string{target}); code != 0 {
				return empty, code
			}
		} else {
			sh.dirStack = append([]string{sh.cwdLogical}, sh.dirStack...)
			if _, code := sh.cdBuiltin(args); code != 0 {
				sh.dirStack = sh.dirStack[1:]
				return empty, code
			}
		}
		return sh.dirsBuiltin("dirs", nil)
	case "popd":
		if len(sh.dirStack) == 0 {
			fmt.Fprintln(sh.stderr, "popd: directory stack empty")
			return empty, 1
		}
		target := sh.dirStack[0]
		sh.dirStack = sh.dirStack[1:]
		if _, code := sh.cdBuiltin([]string{target}); code != 0 {
			return empty, code
		}
		return sh.dirsBuiltin("dirs", nil)
	}
	return empty, 1
}

// ---------- export / readonly / unset / local / declare ----------

func (sh *shell) exportBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	sh.ensureInit()
	funcMode, unexport, printMode := false, false, false
	var rest []string
	for _, a := range args {
		if len(rest) == 0 && strings.HasPrefix(a, "-") && a != "-" {
			for i := 1; i < len(a); i++ {
				switch a[i] {
				case 'f':
					funcMode = true
				case 'n':
					unexport = true
				case 'p':
					printMode = true
				}
			}
			continue
		}
		rest = append(rest, a)
	}
	if printMode || len(rest) == 0 {
		var b strings.Builder
		if funcMode {
			for name := range sh.funcs {
				if _, ok := os.LookupEnv("BASH_FUNC_" + name + "%%"); ok {
					fmt.Fprintf(&b, "declare -fx %s\n", name)
				}
			}
			return value{nil, b.String(), "text"}, 0
		}
		var names []string
		for k := range sh.exported {
			names = append(names, k)
		}
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if validName(k) && !sh.exported[k] {
				names = append(names, k)
			}
		}
		sort.Strings(names)
		seen := map[string]bool{}
		for _, k := range names {
			if seen[k] {
				continue
			}
			seen[k] = true
			fmt.Fprintf(&b, "declare -x %s=%s\n", k, shellQuote(sh.varGetRaw(k)))
		}
		return value{nil, b.String(), "text"}, 0
	}
	code := 0
	for _, a := range rest {
		if funcMode {
			body, ok := sh.funcs[a]
			if !ok {
				fmt.Fprintf(sh.stderr, "export: %s: not a function\n", a)
				code = 1
				continue
			}
			if unexport {
				os.Unsetenv("BASH_FUNC_" + a + "%%")
			} else {
				os.Setenv("BASH_FUNC_"+a+"%%", "() { "+funcBodyRepr(body)+"; }")
			}
			continue
		}
		if k, v, ok := strings.Cut(a, "="); ok && validName(k) {
			if !sh.setVar(k, v) {
				code = 1
				continue
			}
			sh.exported[k] = true
			os.Setenv(k, v)
		} else if validName(a) {
			if unexport {
				delete(sh.exported, a)
				os.Unsetenv(a)
			} else {
				sh.exported[a] = true
				if v, ok := sh.vars[a]; ok {
					os.Setenv(a, v)
				}
			}
		} else {
			fmt.Fprintf(sh.stderr, "export: %s: not a valid identifier\n", a)
			code = 1
		}
	}
	return empty, code
}

func (sh *shell) readonlyBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	sh.ensureInit()
	printMode := false
	var rest []string
	for _, a := range args {
		if a == "-p" {
			printMode = true
			continue
		}
		if a == "-f" || a == "-a" || a == "-A" {
			continue
		}
		rest = append(rest, a)
	}
	if printMode || len(rest) == 0 {
		var names []string
		for k := range sh.readonlyVars {
			names = append(names, k)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, k := range names {
			fmt.Fprintf(&b, "declare -r %s=%s\n", k, shellQuote(sh.varGetRaw(k)))
		}
		return value{nil, b.String(), "text"}, 0
	}
	code := 0
	for _, a := range rest {
		if k, v, ok := strings.Cut(a, "="); ok && validName(k) {
			if sh.readonlyVars[k] {
				fmt.Fprintf(sh.stderr, "cash: %s: readonly variable\n", k)
				code = 1
				continue
			}
			sh.vars[k] = v
			sh.readonlyVars[k] = true
		} else if validName(a) {
			sh.readonlyVars[a] = true
		} else {
			fmt.Fprintf(sh.stderr, "readonly: %s: not a valid identifier\n", a)
			code = 1
		}
	}
	return empty, code
}

func (sh *shell) unsetBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	sh.ensureInit()
	funcMode := false
	var rest []string
	for _, a := range args {
		switch a {
		case "-f":
			funcMode = true
		case "-v", "-n":
		default:
			rest = append(rest, a)
		}
	}
	code := 0
	for _, a := range rest {
		if funcMode {
			delete(sh.funcs, a)
			continue
		}
		if sh.readonlyVars[a] {
			fmt.Fprintf(sh.stderr, "unset: %s: cannot unset: readonly variable\n", a)
			code = 1
			continue
		}
		sh.unsetVar(a)
		delete(sh.funcs, a)
	}
	return empty, code
}

func (sh *shell) localBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	sh.ensureInit()
	if sh.funcDepth == 0 || len(sh.localStack) == 0 {
		fmt.Fprintln(sh.stderr, "local: can only be used in a function")
		return empty, 1
	}
	frame := sh.localStack[len(sh.localStack)-1]
	code := 0
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue // -r/-x/-i accepted, plain local semantics
		}
		k, v, hasVal := strings.Cut(a, "=")
		if !validName(k) {
			fmt.Fprintf(sh.stderr, "local: %s: not a valid identifier\n", a)
			code = 1
			continue
		}
		if _, saved := frame[k]; !saved {
			if old, ok := sh.vars[k]; ok {
				oldCopy := old
				frame[k] = &oldCopy
			} else {
				frame[k] = nil
			}
		}
		if hasVal {
			// local x=$(false) masks the substitution status
			// in bash (status 0); errexit does not fire on it
			sh.setVar(k, v)
		} else if _, ok := sh.vars[k]; !ok {
			sh.vars[k] = ""
		}
	}
	return empty, code
}

func (sh *shell) declareBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	sh.ensureInit()
	funcList, funcNames, printMode := false, false, false
	exportMode, readonlyMode := false, false
	var rest []string
	for _, a := range args {
		if len(rest) == 0 && strings.HasPrefix(a, "-") && a != "-" {
			for i := 1; i < len(a); i++ {
				switch a[i] {
				case 'f':
					funcList = true
				case 'F':
					funcNames = true
				case 'p':
					printMode = true
				case 'x':
					exportMode = true
				case 'r':
					readonlyMode = true
				case 'a', 'A':
					fmt.Fprintf(sh.stderr, "declare: -%c: arrays not implemented in cash, refusing rather than faking them\n", a[i])
					return empty, 1
				}
			}
			continue
		}
		rest = append(rest, a)
	}
	if funcNames || (funcList && len(rest) == 0) {
		var names []string
		for n := range sh.funcs {
			names = append(names, n)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, n := range names {
			if funcNames {
				fmt.Fprintf(&b, "declare -f %s\n", n)
			} else {
				fmt.Fprintf(&b, "%s () \n{ \n    %s\n}\n", n, nodeRepr(sh.funcs[n]))
			}
		}
		return value{nil, b.String(), "text"}, 0
	}
	if funcList {
		var b strings.Builder
		code := 0
		for _, n := range rest {
			if body, ok := sh.funcs[n]; ok {
				fmt.Fprintf(&b, "%s () \n{ \n    %s\n}\n", n, nodeRepr(body))
			} else {
				code = 1
			}
		}
		return value{nil, b.String(), "text"}, code
	}
	if printMode {
		if len(rest) == 0 {
			return sh.setBuiltin(nil)
		}
		var b strings.Builder
		code := 0
		for _, n := range rest {
			if !sh.varIsset(n) {
				fmt.Fprintf(sh.stderr, "declare: %s: not found\n", n)
				code = 1
				continue
			}
			attrs := "-"
			if sh.exported[n] {
				attrs += "x"
			}
			if sh.readonlyVars[n] {
				attrs += "r"
			}
			if attrs == "-" {
				attrs = "--"
			}
			fmt.Fprintf(&b, "declare %s %s=%s\n", attrs, n, shellQuote(sh.varGetRaw(n)))
		}
		return value{nil, b.String(), "text"}, code
	}
	// assignments; inside a function declare is local in bash
	if sh.funcDepth > 0 {
		out, code := sh.localBuiltin(rest)
		if exportMode {
			for _, a := range rest {
				k, _, _ := strings.Cut(a, "=")
				sh.exported[k] = true
				os.Setenv(k, sh.varGetRaw(k))
			}
		}
		if readonlyMode {
			for _, a := range rest {
				k, _, _ := strings.Cut(a, "=")
				sh.readonlyVars[k] = true
			}
		}
		return out, code
	}
	code := 0
	for _, a := range rest {
		if k, v, ok := strings.Cut(a, "="); ok && validName(k) {
			if !sh.setVar(k, v) {
				code = 1
				continue
			}
			if exportMode {
				sh.exported[k] = true
				os.Setenv(k, v)
			}
			if readonlyMode {
				sh.readonlyVars[k] = true
			}
		} else if validName(a) {
			if _, ok := sh.vars[a]; !ok {
				sh.vars[a] = ""
			}
		} else {
			fmt.Fprintf(sh.stderr, "declare: %s: not a valid identifier\n", a)
			code = 1
		}
	}
	return empty, code
}

// ---------- alias / hash / umask ----------

func (sh *shell) aliasBuiltin(args []string) (value, int) {
	sh.ensureInit()
	if len(args) == 0 {
		var names []string
		for n := range sh.aliases {
			names = append(names, n)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "alias %s=%s\n", n, shellQuote(sh.aliases[n]))
		}
		return value{nil, b.String(), "text"}, 0
	}
	code := 0
	var b strings.Builder
	for _, a := range args {
		if a == "-p" {
			continue
		}
		if k, v, ok := strings.Cut(a, "="); ok && k != "" {
			sh.aliases[k] = v
		} else if v, ok := sh.aliases[a]; ok {
			fmt.Fprintf(&b, "alias %s=%s\n", a, shellQuote(v))
		} else {
			fmt.Fprintf(sh.stderr, "alias: %s: not found\n", a)
			code = 1
		}
	}
	return value{nil, b.String(), "text"}, code
}

func (sh *shell) unaliasBuiltin(args []string) (value, int) {
	sh.ensureInit()
	code := 0
	for _, a := range args {
		if a == "-a" {
			sh.aliases = map[string]string{}
			continue
		}
		if _, ok := sh.aliases[a]; ok {
			delete(sh.aliases, a)
		} else {
			fmt.Fprintf(sh.stderr, "unalias: %s: not found\n", a)
			code = 1
		}
	}
	return value{nil, "", "text"}, code
}

func (sh *shell) hashBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	sh.ensureInit()
	if len(args) == 0 {
		if len(sh.hashTable) == 0 {
			fmt.Fprintln(sh.stderr, "hash: hash table empty")
			return empty, 1
		}
		var b strings.Builder
		b.WriteString("hits\tcommand\n")
		var names []string
		for n := range sh.hashTable {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(&b, "   0\t%s\n", sh.hashTable[n])
		}
		return value{nil, b.String(), "text"}, 0
	}
	code := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-r":
			sh.hashTable = map[string]string{}
		case "-l":
			var b strings.Builder
			for n, p := range sh.hashTable {
				fmt.Fprintf(&b, "builtin hash -p %s %s\n", p, n)
			}
			return value{nil, b.String(), "text"}, 0
		case "-d":
			i++
			if i < len(args) {
				delete(sh.hashTable, args[i])
			}
		case "-t":
			i++
			if i < len(args) {
				if p, ok := sh.hashTable[args[i]]; ok {
					return value{nil, p + "\n", "text"}, 0
				}
				fmt.Fprintf(sh.stderr, "hash: %s: not found\n", args[i])
				code = 1
			}
		case "-p":
			if i+2 < len(args) {
				sh.hashTable[args[i+2]] = args[i+1]
				i += 2
			}
		default:
			if path, err := exec.LookPath(a); err == nil {
				sh.hashTable[a] = path
			} else {
				fmt.Fprintf(sh.stderr, "hash: %s: not found\n", a)
				code = 1
			}
		}
	}
	return empty, code
}

func (sh *shell) umaskBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	symbolic := false
	var rest []string
	for _, a := range args {
		if a == "-S" {
			symbolic = true
		} else if a == "-p" {
			// print in reusable form, handled below
			_ = symbolic
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		cur := syscall.Umask(0)
		syscall.Umask(cur)
		if symbolic {
			return value{nil, umaskSymbolic(cur) + "\n", "text"}, 0
		}
		return value{nil, fmt.Sprintf("%04o\n", cur), "text"}, 0
	}
	if n, err := strconv.ParseInt(rest[0], 8, 32); err == nil {
		syscall.Umask(int(n))
		return empty, 0
	}
	fmt.Fprintf(sh.stderr, "umask: %s: invalid mask (octal supported)\n", rest[0])
	return empty, 1
}

func umaskSymbolic(mask int) string {
	perm := 0o777 &^ mask
	part := func(bits int) string {
		s := ""
		if bits&4 != 0 {
			s += "r"
		}
		if bits&2 != 0 {
			s += "w"
		}
		if bits&1 != 0 {
			s += "x"
		}
		return s
	}
	return fmt.Sprintf("u=%s,g=%s,o=%s", part(perm>>6&7), part(perm>>3&7), part(perm&7))
}

// ---------- echo / printf ----------

func echoBuiltin(args []string, xpg bool) string {
	newline := true
	escapes := xpg
	i := 0
	for i < len(args) {
		a := args[i]
		if len(a) >= 2 && a[0] == '-' && strings.Trim(a[1:], "neE") == "" {
			for _, c := range a[1:] {
				switch c {
				case 'n':
					newline = false
				case 'e':
					escapes = true
				case 'E':
					escapes = false
				}
			}
			i++
			continue
		}
		break
	}
	s := strings.Join(args[i:], " ")
	if escapes {
		s = interpretEscapes(s)
	}
	if newline {
		s += "\n"
	}
	return s
}

func interpretEscapes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'a':
				b.WriteByte('\a')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'v':
				b.WriteByte('\v')
			case 'e':
				b.WriteByte(0x1b)
			case '\\':
				b.WriteByte('\\')
			case 'c':
				return b.String()
			case '0':
				// \0NNN octal
				j := i + 1
				val := 0
				for j < len(s) && j < i+4 && s[j] >= '0' && s[j] <= '7' {
					val = val*8 + int(s[j]-'0')
					j++
				}
				b.WriteByte(byte(val))
				i = j - 1
			case 'x':
				if i+2 < len(s) {
					if n, err := strconv.ParseInt(s[i+1:i+3], 16, 32); err == nil {
						b.WriteByte(byte(n))
						i += 2
						continue
					}
				}
				b.WriteString("\\x")
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (sh *shell) printfBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	varName := ""
	for len(args) > 0 && (args[0] == "-v" || args[0] == "--") {
		if args[0] == "-v" && len(args) > 1 {
			varName = args[1]
			args = args[2:]
		} else {
			args = args[1:]
			break
		}
	}
	if len(args) == 0 {
		fmt.Fprintln(sh.stderr, "printf: usage: printf [-v var] format [arguments]")
		return empty, 2
	}
	format, rest := args[0], args[1:]
	var b strings.Builder
	// format is reused until arguments are consumed
	for {
		consumed, out := printfOnce(format, rest)
		b.WriteString(out)
		rest = rest[consumed:]
		if len(rest) == 0 || consumed == 0 {
			break
		}
	}
	if varName != "" {
		sh.setVar(varName, b.String())
		return empty, 0
	}
	return value{nil, b.String(), "text"}, 0
}

// printfOnce runs one format pass, returns args consumed + output.
func printfOnce(format string, args []string) (int, string) {
	var b strings.Builder
	argi := 0
	next := func() string {
		if argi < len(args) {
			v := args[argi]
			argi++
			return v
		}
		return ""
	}
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c == '\\' && i+1 < len(format) {
			b.WriteString(interpretEscapes(format[i : i+2]))
			i++
			continue
		}
		if c != '%' {
			b.WriteByte(c)
			continue
		}
		// parse %[flags][width][.precision]verb
		j := i + 1
		if j < len(format) && format[j] == '%' {
			b.WriteByte('%')
			i = j
			continue
		}
		start := j
		for j < len(format) && strings.ContainsRune("-+ #0", rune(format[j])) {
			j++
		}
		for j < len(format) && format[j] >= '0' && format[j] <= '9' {
			j++
		}
		if j < len(format) && format[j] == '.' {
			j++
			for j < len(format) && format[j] >= '0' && format[j] <= '9' {
				j++
			}
		}
		if j >= len(format) {
			b.WriteString(format[i:])
			break
		}
		verb := format[j]
		spec := "%" + format[start:j]
		arg := next()
		switch verb {
		case 's':
			b.WriteString(fmt.Sprintf(spec+"s", arg))
		case 'b':
			b.WriteString(fmt.Sprintf(spec+"s", interpretEscapes(arg)))
		case 'q':
			b.WriteString(shellQuote(arg))
		case 'c':
			ch := ""
			if arg != "" {
				ch = arg[:1]
			}
			b.WriteString(fmt.Sprintf(spec+"s", ch))
		case 'd', 'i':
			n, _ := strconv.ParseInt(strings.TrimSpace(arg), 0, 64)
			if len(arg) > 0 && (arg[0] == '\'' || arg[0] == '"') && len(arg) > 1 {
				n = int64(arg[1])
			}
			b.WriteString(fmt.Sprintf(spec+"d", n))
		case 'u':
			n, _ := strconv.ParseUint(strings.TrimSpace(arg), 0, 64)
			b.WriteString(fmt.Sprintf(spec+"d", n))
		case 'x', 'X', 'o':
			n, _ := strconv.ParseInt(strings.TrimSpace(arg), 0, 64)
			b.WriteString(fmt.Sprintf(spec+string(verb), n))
		case 'f', 'e', 'E', 'g', 'G':
			f, _ := strconv.ParseFloat(strings.TrimSpace(arg), 64)
			b.WriteString(fmt.Sprintf(spec+string(verb), f))
		default:
			b.WriteString(fmt.Sprintf(spec+"s", arg))
		}
		i = j
	}
	return argi, b.String()
}

// ---------- break/continue/return/shift ----------

func (sh *shell) breakContinue(args []string, isBreak bool) int {
	name := "continue"
	if isBreak {
		name = "break"
	}
	if sh.loopDepth == 0 {
		fmt.Fprintf(sh.stderr, "%s: only meaningful in a `for', `while', or `until' loop\n", name)
		return 1
	}
	n := 1
	if len(args) > 0 {
		v, err := strconv.Atoi(args[0])
		if err != nil || v < 1 {
			fmt.Fprintf(sh.stderr, "%s: %s: numeric argument required\n", name, args[0])
			return 1
		}
		n = v
	}
	if isBreak {
		sh.breakFlag = true
		sh.breakLevels = n
	} else {
		sh.continueFlag = true
		sh.contLevels = n
	}
	return 0
}

func (sh *shell) returnBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	if sh.funcDepth == 0 && sh.sourceKind != "source" && sh.sourceKind != "rc" {
		fmt.Fprintln(sh.stderr, "return: can only `return' from a function or sourced script")
		return empty, 1
	}
	code := sh.lastExit
	if len(args) > 0 {
		if n, err := strconv.Atoi(args[0]); err == nil {
			code = n
		} else {
			fmt.Fprintf(sh.stderr, "return: %s: numeric argument required\n", args[0])
			return empty, 2
		}
	}
	sh.returnFlag = true
	return empty, code
}

func (sh *shell) shiftBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	n := 1
	if len(args) > 0 {
		v, err := strconv.Atoi(args[0])
		if err != nil || v < 0 {
			fmt.Fprintf(sh.stderr, "shift: %s: numeric argument required\n", args[0])
			return empty, 1
		}
		n = v
	}
	if n > len(sh.positional) {
		if sh.shoptOn("shift_verbose") {
			fmt.Fprintln(sh.stderr, "shift: shift count out of range")
		}
		return empty, 1
	}
	sh.positional = sh.positional[n:]
	return empty, 0
}

// ---------- source / exec / command / type ----------

func (sh *shell) sourceBuiltin(args []string) (value, int) {
	empty := value{nil, "", "text"}
	if len(args) == 0 {
		fmt.Fprintln(sh.stderr, "source: filename argument required")
		return empty, 2
	}
	path := args[0]
	if !strings.Contains(path, "/") && sh.shoptOn("sourcepath") {
		// bash searches PATH for a readable file, executable
		// bit not required (unlike LookPath)
		if _, err := os.Stat(path); err != nil {
			for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
				if dir == "" {
					dir = "."
				}
				cand := filepath.Join(dir, path)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					path = cand
					break
				}
			}
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(sh.stderr, "cash: %s: %s\n", args[0], errText(err))
		return empty, 1
	}
	savedPositional := sh.positional
	if len(args) > 1 {
		sh.positional = args[1:]
	}
	code := sh.runProgram(string(b), "source")
	sh.positional = savedPositional
	if sh.returnFlag {
		sh.returnFlag = false
	}
	sh.returnTrap(code, true)
	return empty, code
}

func (sh *shell) execBuiltin(cmd *command) (value, int) {
	empty := value{nil, "", "text"}
	args := cmd.args[1:]
	// exec -a name, -c, -l flags
	argv0 := ""
	clearEnv := false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		switch args[0] {
		case "-a":
			if len(args) > 1 {
				argv0 = args[1]
				args = args[2:]
				continue
			}
		case "-c":
			clearEnv = true
		case "-l":
			// login argv0 dash, applied below
			argv0 = "-"
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return empty, 0 // redirects already prepared
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintf(sh.stderr, "cash: exec: %s: not found\n", args[0])
		if sh.shoptOn("execfail") || sh.inInteractiveLoop {
			return empty, 127
		}
		sh.exitFlag = true
		sh.exitCode = 127
		return empty, 127
	}
	sh.runExitTrap()
	argv := append([]string(nil), args...)
	if argv0 == "-" {
		argv[0] = "-" + filepath.Base(args[0])
	} else if argv0 != "" {
		argv[0] = argv0
	}
	env := os.Environ()
	if clearEnv {
		env = nil
	}
	syscall.Exec(path, argv, env)
	// Exec only returns on failure
	fmt.Fprintf(sh.stderr, "cash: exec: %s: %v\n", args[0], err)
	if sh.shoptOn("execfail") || sh.inInteractiveLoop {
		return empty, 126
	}
	sh.exitFlag = true
	sh.exitCode = 126
	return empty, 126
}

func (sh *shell) commandBuiltin(cmd *command, in value) (value, int) {
	empty := value{nil, "", "text"}
	args := cmd.args[1:]
	verbose, describe := false, false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" && args[0] != "--" {
		for i := 1; i < len(args[0]); i++ {
			switch args[0][i] {
			case 'v':
				verbose = true
			case 'V':
				describe = true
			case 'p':
				// default PATH search; cash PATH is already the search path
			}
		}
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return empty, 0
	}
	if verbose || describe {
		return sh.typeBuiltinMode(args, describe, false)
	}
	// execute bypassing functions (aliases never expanded here:
	// the word after command is not in command position)
	sub := *cmd
	sub.args = args
	return sh.execCmdNoFunc(&sub, in)
}

func (sh *shell) typeBuiltin(args []string) (value, int) {
	describe, typeOnly, pathOnly, all := false, false, false, false
	var rest []string
	for _, a := range args {
		if len(rest) == 0 && strings.HasPrefix(a, "-") && a != "-" {
			for i := 1; i < len(a); i++ {
				switch a[i] {
				case 't':
					typeOnly = true
				case 'p', 'P':
					pathOnly = true
				case 'a':
					all = true
				}
			}
			continue
		}
		rest = append(rest, a)
	}
	_ = describe
	if len(rest) == 0 {
		return value{nil, "", "text"}, 1
	}
	if typeOnly {
		var b strings.Builder
		code := 0
		for _, name := range rest {
			t := sh.typeOf(name)
			if t == "" {
				code = 1
				continue
			}
			b.WriteString(t + "\n")
		}
		return value{nil, b.String(), "text"}, code
	}
	if pathOnly {
		var b strings.Builder
		code := 0
		for _, name := range rest {
			if path, err := exec.LookPath(name); err == nil {
				b.WriteString(path + "\n")
			} else {
				code = 1
			}
		}
		return value{nil, b.String(), "text"}, code
	}
	return sh.typeBuiltinMode(rest, true, all)
}

func (sh *shell) typeOf(name string) string {
	sh.ensureInit()
	if _, ok := sh.aliases[name]; ok {
		return "alias"
	}
	if isKeyword(name) {
		return "keyword"
	}
	if _, ok := sh.funcs[name]; ok {
		return "function"
	}
	if isBuiltin(name) {
		return "builtin"
	}
	if _, err := exec.LookPath(name); err == nil {
		return "file"
	}
	return ""
}

func isKeyword(name string) bool {
	switch name {
	case "if", "then", "else", "elif", "fi", "case", "esac", "for",
		"while", "until", "do", "done", "in", "function", "select",
		"time", "coproc", "[[", "]]", "{", "}", "!":
		return true
	}
	return false
}

// typeBuiltinMode: command -v (describe=false, terse) and
// command -V / type (describe=true).
func (sh *shell) typeBuiltinMode(names []string, describe, all bool) (value, int) {
	sh.ensureInit()
	var b strings.Builder
	code := 0
	for _, name := range names {
		found := false
		if val, ok := sh.aliases[name]; ok {
			found = true
			if describe {
				fmt.Fprintf(&b, "%s is aliased to `%s'\n", name, val)
			} else {
				fmt.Fprintf(&b, "alias %s=%s\n", name, shellQuote(val))
			}
			if !all {
				continue
			}
		}
		if isKeyword(name) {
			found = true
			if describe {
				fmt.Fprintf(&b, "%s is a shell keyword\n", name)
			} else {
				b.WriteString(name + "\n")
			}
			if !all {
				continue
			}
		}
		if _, ok := sh.funcs[name]; ok {
			found = true
			if describe {
				fmt.Fprintf(&b, "%s is a function\n", name)
			} else {
				b.WriteString(name + "\n")
			}
			if !all {
				continue
			}
		}
		if isBuiltin(name) {
			found = true
			if describe {
				fmt.Fprintf(&b, "%s is a shell builtin\n", name)
			} else {
				b.WriteString(name + "\n")
			}
			if !all {
				continue
			}
		}
		if path, err := exec.LookPath(name); err == nil {
			found = true
			if describe {
				fmt.Fprintf(&b, "%s is %s\n", name, path)
			} else {
				b.WriteString(path + "\n")
			}
			continue
		}
		if !found {
			fmt.Fprintf(sh.stderr, "cash: type: %s: not found\n", name)
			code = 1
		}
	}
	return value{nil, b.String(), "text"}, code
}

func (sh *shell) disownBuiltin(args []string) int {
	sh.ensureInit()
	if len(args) == 0 {
		if j := sh.jobs.latest(); j != nil {
			sh.jobs.remove(j.id)
			return 0
		}
		return 1
	}
	code := 0
	for _, a := range args {
		if a == "-a" {
			for _, j := range sh.jobs.all() {
				sh.jobs.remove(j.id)
			}
			continue
		}
		if j := sh.resolveJobArg(a); j != nil {
			sh.jobs.remove(j.id)
		} else {
			code = 1
		}
	}
	return code
}

func (sh *shell) ulimitBuiltin(args []string) value {
	var b strings.Builder
	limits := []struct {
		name string
		res  int
	}{
		{"core file size          (blocks, -c)", syscall.RLIMIT_CORE},
		{"data seg size           (kbytes, -d)", syscall.RLIMIT_DATA},
		{"file size               (blocks, -f)", syscall.RLIMIT_FSIZE},
		{"max locked memory       (kbytes, -l)", 8},
		{"max memory size         (kbytes, -m)", 5},
		{"open files              (-n)", syscall.RLIMIT_NOFILE},
		{"pipe size            (512 bytes, -p)", -1},
		{"stack size              (kbytes, -s)", syscall.RLIMIT_STACK},
		{"cpu time               (seconds, -t)", syscall.RLIMIT_CPU},
		{"max user processes              (-u)", 6},
		{"virtual memory          (kbytes, -v)", 9},
	}
	for _, l := range limits {
		val := "unlimited"
		if l.res >= 0 {
			var rl syscall.Rlimit
			if err := syscall.Getrlimit(l.res, &rl); err == nil && rl.Cur != ^uint64(0) {
				val = strconv.FormatUint(rl.Cur, 10)
			}
		}
		fmt.Fprintf(&b, "%s %s\n", l.name, val)
	}
	return value{nil, b.String(), "text"}
}

func (sh *shell) compgenBuiltin(args []string) (value, int) {
	sh.ensureInit()
	action, prefix := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-A":
			if i+1 < len(args) {
				action = args[i+1]
				i++
			}
		case "-c":
			action = "command"
		case "-b":
			action = "builtin"
		case "-a":
			action = "alias"
		case "-k":
			action = "keyword"
		case "-f":
			action = "file"
		case "-d":
			action = "directory"
		case "-v":
			action = "variable"
		case "-e":
			action = "export"
		case "-F", "-C", "-G", "-P", "-S", "-X", "-o", "-O":
			i++ // consume arg, unsupported action detail
		default:
			prefix = args[i]
		}
	}
	var names []string
	switch action {
	case "builtin":
		names = builtinNames()
	case "alias":
		for n := range sh.aliases {
			names = append(names, n)
		}
	case "function":
		for n := range sh.funcs {
			names = append(names, n)
		}
	case "keyword":
		names = []string{"if", "then", "else", "elif", "fi", "case", "esac",
			"for", "while", "until", "do", "done", "in", "function"}
	case "variable", "export":
		for k := range sh.vars {
			names = append(names, k)
		}
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			names = append(names, k)
		}
	case "file", "directory":
		dir := "."
		pat := prefix
		if idx := strings.LastIndex(prefix, "/"); idx >= 0 {
			dir, pat = prefix[:idx+1], prefix[idx+1:]
		}
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if action == "directory" && !e.IsDir() {
					continue
				}
				name := e.Name()
				if dir != "." {
					name = dir + name
				}
				names = append(names, name)
			}
		}
		_ = pat
	case "command":
		seen := map[string]bool{}
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !seen[e.Name()] {
					seen[e.Name()] = true
					names = append(names, e.Name())
				}
			}
		}
		names = append(names, builtinNames()...)
	default:
		return value{nil, "", "text"}, 1
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		if strings.HasPrefix(n, prefix) || action == "file" || action == "directory" {
			if action == "file" || action == "directory" {
				if !strings.HasPrefix(n, prefix) {
					continue
				}
			}
			b.WriteString(n + "\n")
		}
	}
	return value{nil, b.String(), "text"}, 0
}

// getopts optstring var [args...]: OPTIND/OPTARG, leading :
// silent errors, trailing : means option takes an argument.
func (sh *shell) getoptsBuiltin(args []string) int {
	sh.ensureInit()
	if len(args) < 2 {
		fmt.Fprintln(sh.stderr, "getopts: usage: getopts optstring var [args]")
		return 2
	}
	optstring, varName := args[0], args[1]
	rest := args[2:]
	if len(rest) == 0 {
		rest = sh.positional
	}
	optind, _ := strconv.Atoi(sh.varGetRaw("OPTIND"))
	if optind < 1 {
		optind = 1
	}
	silent := strings.HasPrefix(optstring, ":")
	opts := strings.TrimPrefix(optstring, ":")
	idx := optind - 1
	if idx >= len(rest) || rest[idx] == "--" || !strings.HasPrefix(rest[idx], "-") || rest[idx] == "-" {
		if idx < len(rest) && rest[idx] == "--" {
			sh.setVar("OPTIND", strconv.Itoa(optind+1))
		}
		return 1
	}
	cluster := rest[idx][1:]
	// position within cluster tracked via OPTIND fractional hack:
	// cash stores cluster offset in a hidden var
	off, _ := strconv.Atoi(sh.vars["__cash_getopts_off"])
	if off >= len(cluster) {
		off = 0
	}
	c := cluster[off]
	off++
	oi := strings.IndexByte(opts, c)
	if oi < 0 {
		if silent {
			sh.setVar(varName, "?")
			sh.setVar("OPTARG", string(c))
		} else {
			fmt.Fprintf(sh.stderr, "cash: illegal option -- %c\n", c)
			sh.setVar(varName, "?")
		}
	} else if oi+1 < len(opts) && opts[oi+1] == ':' {
		// takes an argument: rest of cluster or next arg
		if off < len(cluster) {
			sh.setVar("OPTARG", cluster[off:])
			off = len(cluster)
		} else if idx+1 < len(rest) {
			sh.setVar("OPTARG", rest[idx+1])
			optind++
		} else {
			if silent {
				sh.setVar(varName, ":")
			} else {
				fmt.Fprintf(sh.stderr, "cash: option requires an argument -- %c\n", c)
				sh.setVar(varName, "?")
			}
			sh.setVar("OPTARG", string(c))
			off = len(cluster)
			sh.vars["__cash_getopts_off"] = "0"
			sh.setVar("OPTIND", strconv.Itoa(optind+1))
			return 0
		}
		sh.setVar(varName, string(c))
	} else {
		sh.setVar(varName, string(c))
		sh.setVar("OPTARG", "")
	}
	if off >= len(cluster) {
		sh.vars["__cash_getopts_off"] = "0"
		sh.setVar("OPTIND", strconv.Itoa(optind+1))
	} else {
		sh.vars["__cash_getopts_off"] = strconv.Itoa(off)
		sh.setVar("OPTIND", strconv.Itoa(optind))
	}
	return 0
}

func (sh *shell) helpBuiltin(args []string) (value, int) {
	if len(args) == 0 {
		var b strings.Builder
		b.WriteString("cash (casu-shell) builtins:\n")
		names := builtinNames()
		for i, n := range names {
			fmt.Fprintf(&b, "%-12s", n)
			if i%6 == 5 {
				b.WriteString("\n")
			}
		}
		b.WriteString("\nhelp set | help shopt | help <builtin>; cash --help for invocation parity\n")
		return value{nil, b.String(), "text"}, 0
	}
	switch args[0] {
	case "set":
		return value{nil, setUsage + "\nset -o lists options; set +o lists them as commands; set -- args sets positional params\n", "text"}, 0
	case "shopt":
		return value{nil, "shopt [-pqsu] [-o] [optname...]\n-s enable, -u disable, -q quiet status, -p print as commands, -o set -o options\n", "text"}, 0
	default:
		if isBuiltin(args[0]) {
			return value{nil, args[0] + ": shell builtin (cash)\n", "text"}, 0
		}
		fmt.Fprintf(sh.stderr, "help: no help topics match `%s'\n", args[0])
		return value{nil, "", "text"}, 1
	}
}

func marshalJSON(objs []map[string]any) string {
	b, _ := json.Marshal(objs)
	return string(b)
}

// funcBodyRepr unwraps a group body so export -f does not
// double-brace.
func funcBodyRepr(body node) string {
	if g, ok := body.(*groupNode); ok {
		return nodeRepr(g.body)
	}
	return nodeRepr(body)
}
