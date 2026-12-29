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
install/reinstall.sh   # idempotent: static build -> ~/.local/bin/casu-shell, /etc/shells, chsh (bootstraps go if missing)
install/doctor.sh      # binary/shells/passwd + -c cleanliness + refusal checks (also: casu-shell --doctor)
install/rollback.sh    # restore /bin/bash login shell (binary + shells entry kept)
```

orient prompt: receipt scope is the shell session / agent instance, not the day — repeats each new session until `casu orient` runs in that session (receipt on run, never on show; trivial commands neither trigger nor consume). session id: `CASU_SHELL_SESSION_ID` (exported to children), else `JARVIS_SESSION_ID` (runtime per-agent-instance; subagents fresh each), else generated per shell process. receipt `~/.cache/casu-shell/orient-sessions/<sha256(session id)>`; `casu orient` writes it directly too, so the bash/shim path orients the same session. interactive = stderr before first non-trivial command; non-interactive = injected into first non-trivial command's buffered stdout (json gets an `orient_prompt` envelope field). `CASU_SHELL_ORIENT=0` dismisses. test flag `CASU_SHELL_LAUNCH_STDOUT=1`: launch banner on stdout at session start (interactive + `-c`, empty command included), suppressing the duplicate orient prompt that session; default off.

exec.pre veto (spec tx-lifecycle): shell-cheap bindings evaluate before a state-changing command runs — orient-receipt, doctor-ok, destructive-verify, transition table. deny prevents execution (redirect targets untouched), structured envelope `{decision:"deny",binding,reason,remedy,doc,exit:126}` on stdout, concise refusal on stderr, firing recorded. allow is silent. same protocol via `casu lifecycle exec-pre`.

## dogfood

friction log `DOGFOOD.md`, discipline in its header. in-shell:
`friction <note...>` appends timestamped entry with last-command
context; `friction list [--limit n]|count|review` reads it back
(structured objects, pipeline-ready). log path override
`CASU_SHELL_DOGFOOD`. casu side: `casu friction list|count|review`,
counts + weekly review-due in doctor/dashboard.
