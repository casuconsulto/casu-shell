# casu-shell

posix-surface shell with powershell structured-object pipelines. every command classified, transition-validated against the casu transition table, and recorded; invalid transitions refused with documentation surfaced.

go core, javascript extensions planned. spec: casuconsulto/specs `casu-shell.md`.

## slice 1

parser subset (simple commands, pipelines, redirects, quoting, `$VAR`, env prefix, `&&`/`||`/`;`), object pipeline with enrichers (`ls`, `git status`, json stdout), object builtins `count`/`json`/`where`, classification + refusal + jsonl recording.

```sh
go build -o casu-shell .
./casu-shell -c 'ls | count'
CASU_SHELL_DOCTOR=red ./casu-shell -c 'git push'   # refused, docs surfaced
```

state via `CASU_SHELL_DOCTOR` (ok/red/unknown), `CASU_SHELL_TX` (open/none), table via `CASU_SHELL_TRANSITIONS` (default `~/workspace/casu/transitions.json`), log via `CASU_SHELL_LOG`.


## slice 2

real casu state (`casu shell-state --json`: doctor red = unacknowledged error kinds, tx open from snapshots; 60s cache, env-fed state removed), conventions gates surface on state-changing commands, js extension protocol (`extensions/host.js` bun json-lines; enrichers/builtins declared in js, example `ps` enricher + `fields` builtin), posix completeness: functions, if/elif/else, for, while/until, subshell, group, command substitution `$(...)`/backticks, arithmetic `$((...))`, glob, test/[ ], break/return/shift/local, `${VAR:-default}`, `$?`.

## slice 3

heredoc (`<<`, `<<-` tab-strip, quoted delimiter = literal, unquoted = `$VAR`/`$(...)` expansion, multiple per line, compound `while read ... done <<EOF`), `case`/`esac` (glob patterns, `a|b` alternates, optional leading paren), `trap` (EXIT/INT/TERM/HUP/QUIT/USR1/USR2, list, `trap - SIG` remove, `trap '' SIG` ignore), job control (`&`, `jobs [-l]`, `fg`, `bg`, `wait`, `kill [-sig] %n|pid`, `$!`/`$$`; no process groups, so no tty foreground handoff), `exit`/`exec`/`read`/`command -v`/`type` builtins, interactive prompt (tty detection, `PS1` with `\w \u \h \$`, `PS2` continuation for heredoc/if/for/while/case/quotes/trailing operators; prompt on stderr, basic scanner line editing, no raw-mode history/arrows).

`-c` contract: zero output pollution — no prompt/banner/recording noise on stdout, stderr only refusals/errors (conventions surfacing is interactive-only). missing transition table falls back to an embedded copy so a login shell never fails to start; root login (passwd home `/root`, workspace `/home/hatch`) resolves casu state/table/log via `/home/hatch`. login/interactive sources `~/.casu-shellrc` only, never bash rc/profile.

```sh
install/reinstall.sh   # idempotent: static build -> ~/.local/bin/cash (casu-shell symlink, same binary), shims -> cash, /etc/shells (cash + casu-shell + /bin/bash), chsh to cash (bootstraps go if missing)
install/doctor.sh      # cash/casu-shell names, shells/passwd, version/help, shims, -c cleanliness + refusal checks (also: cash --doctor)
install/rollback.sh    # restore /bin/bash login shell, one chsh (binaries/shims/shells entries kept, harmless)
```

orient prompt: receipt scope is the shell session / agent instance, not the day — repeats each new session until `casu orient` runs in that session (receipt on run, never on show; trivial commands neither trigger nor consume). session id: `CASU_SHELL_SESSION_ID` (exported to children), else `JARVIS_SESSION_ID` (runtime per-agent-instance; subagents fresh each), else generated per shell process. receipt `~/.cache/casu-shell/orient-sessions/<sha256(session id)>`; `casu orient` writes it directly too, so the bash/shim path orients the same session. interactive = stderr before first non-trivial command; non-interactive = injected into first eligible plain command's buffered stdout (phase 6: never into pipeline/structured/json stdout, no envelope wrapping; deferred to the next plain command, so `ls | json` parses clean in a fresh session and doctor smoke-pipeline passes with or without a receipt). `CASU_SHELL_ORIENT=0` dismisses. test flag `CASU_SHELL_LAUNCH_STDOUT=1`: launch banner on stdout at session start (interactive + `-c`, empty command included), suppressing the duplicate orient prompt that session; default off.

exec.pre veto (spec tx-lifecycle): shell-cheap bindings evaluate before a state-changing command runs — orient-receipt, doctor-ok, destructive-verify, transition table. deny prevents execution (redirect targets untouched), structured envelope `{decision:"deny",binding,reason,remedy,doc,exit:126}` on stdout, concise refusal on stderr, firing recorded. allow is silent. same protocol via `casu lifecycle exec-pre`.

## dogfood

friction log `DOGFOOD.md`, discipline in its header. in-shell:
`friction <note...>` appends timestamped entry with last-command
context; `friction list [--limit n]|count|review` reads it back
(structured objects, pipeline-ready). log path override
`CASU_SHELL_DOGFOOD`. casu side: `casu friction list|count|review`,
counts + weekly review-due in doctor/dashboard.

## cash phases 1-4, 6 (bash argument parity + cash binary + bash alias + orient pipeline, docs/cash.md)

binary is `cash` (`~/.local/bin/cash`, login shell); `casu-shell`
is a symlink to the same binary and both names work indefinitely
(`-cash`/`-casu-shell` argv0 = login). shims git/ssh/rm/scp/rsync
point at cash. `--version`/`--help` say cash. fresh interactive/
login session banner on stderr: `casu-shell is the login shell;
check casu orient` (until casu orient runs in the session;
`CASU_SHELL_ORIENT=0` dismisses). retention hook + ensure script
are backstop drift-healers taught the cash path, not the entry
mechanism. rollback is one chsh to `/bin/bash` (kept in
`/etc/shells` throughout).

phase 4: real `alias`/`unalias` (parse-time expansion, trailing-
space rule, `expand_aliases` shopt gating non-interactive,
on by default interactive). install creates `~/.casu-shellrc`
if absent, never overwrites it, containing `shopt -s
expand_aliases` + `alias bash=cash` — so `bash -c ...`,
`bash -euo pipefail -c ...`, and `bash script.sh` inside
login/interactive cash run cash with full parity and gating;
`command bash`, `\bash`, `/bin/bash` bypass as in bash.
rollback: remove the alias line.
one shared options struct drives invocation flags, `set`, `$-`,
`SHELLOPTS`/`BASHOPTS` (imported from the environment, exported
to children, readonly). three dispositions only: implement,
no-op documented, refuse loud exit 2 naming the flag. silent
ignore is the bug this kills.

implemented: errexit with bash exceptions (condition contexts,
`&&`/`||` non-final, `!` negation, pipeline non-final unless
pipefail; function/subshell/group bodies, assignment
substitution), nounset (`${var:-}` family exempt; exit 127 from
`-c`, 1 from script/stdin), pipefail + `PIPESTATUS`, allexport,
keyword, noglob, hashall (table kept, lookup uncached), monitor/
notify job notices, noexec (syntax still checked), privileged
(no `$ENV`, no exported-function import; import works without
`-p`, `export -f` emits `BASH_FUNC_name%%`), onecmd (script/stdin
only, like bash), verbose, xtrace (`PS4`), braceexpand
(`{a,b}`, `{1..10..2}`, `{a..z}`, zero-pad, nested), noclobber
(`>|` overrides), errtrace/functrace (ERR/DEBUG/RETURN traps),
physical (`cd`/`pwd` `-L`/`-P`, `$PWD`/`$OLDPWD`), ignoreeof,
interactive-comments, emacs/vi/history/nolog state, posix mode
(no structured enrichment, special-builtin assignment
persistence, `$ENV` for interactive, `POSIXLY_CORRECT`, argv0
`sh`). combined and `+` clusters, `-o`/`+o` names, `-O`/`+O`
shopt names, unknown flag/option/shopt exit 2 at invocation.
long options: `--login --norc --noprofile --rcfile/--init-file
--posix --verbose --help --version --dump-strings/
--dump-po-strings` (and `-D`) real; `--noediting --debug`
documented no-ops. invocation forms: `-c command [name args]`,
script [args] (flags after script are positional), `-s [args]`,
`-` stdin with positional args, `--` script. missing script
127, directory 126, syntax error 2. login/interactive source
`~/.casu-shellrc` (`--rcfile` replaces the interactive rc,
missing file warns and continues; `--norc`/`--noprofile` skip
their half). gate at invocation: startup files and orient run
before the program, nothing prompts mid-script. `-c` zero
stdout pollution holds under every flag combination (orient
injection remains the sole documented exception).

brace expansion and glob ported: `* ? [...]` with dotfile rule,
shopt `nullglob failglob dotglob globstar nocaseglob extglob`
(parse-time, like bash) plus `expand_aliases inherit_errexit
lastpipe execfail sourcepath xpg_echo nocasematch autocd
(interactive) cdable_vars cdspell globskipdots promptvars`
real; completion/history/cosmetic shopts are documented
no-ops, unknown shopt refuses like bash. `shopt` lists/sets/
queries (`-s -u -q -p -o`). real `alias`/`unalias` at parse
time. word splitting, `"$@"`, parameter forms
(`${x%.txt} ${x:1:3} ${x/a/b} ${x^^}` etc.), arithmetic
commands and `for (( ))`, `printf`, `getopts`, `hash`, `umask`,
`dirs`/`pushd`/`popd`, `readonly` (assignment exits
non-interactive shells), `unset`, `command -v/-V`, `type -t/-p/-a`.

refused loud exit 2 naming the flag: `--restricted`/`-r`
(oz dec 29: loud refuse for now), `--debugger`,
`--pretty-print`. `declare -a/-A` arrays refuse rather than
fake (no array type yet; `${PIPESTATUS[@]}`/`$@` indexing
work). `suspend` fails loud (no process groups).

deviations, named: `cash - a b` treats `a b` as positional
args per spec; bash 5.2 treats `-` like `--` and tries `a` as
a script. `-V` kept as a casu extension (bash rejects it).
`BASH_ENV` is not sourced (cash is not bash; the casu hook
routes bash into cash). `$BASH_VERSION` reports cash honestly.
`--version`/`--help` name cash, not bash. monitor without a
tty sets the flag without bash's job-control warnings.
histexpand accepted, no `!` expansion (non-interactive bash
agrees; interactive differs). no `sh` symlink is installed.

home rc redirect (cash phase 5, installed dec 29 2026): .bashrc,
.bash_profile, .profile, .zshrc, .zprofile carry a marker-delimited
guard that execs cash on interactive/login entry; -c commands and
scripts never hijacked, broken-cash fallthrough to host shell,
pre-redirect copies in ~/.config/casu-shell/rc-backup/, rollback
via install/rollback.sh --rc-only (byte-identical restore proven).
