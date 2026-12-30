# cash — casu-shell binary, bash argument parity, rc redirect

casu-shell is the project. `cash` is its binary name, the way oilshell's
binary is osh. this spec covers four things oz directed dec 29, 2026:
the `cash` binary name, full parity with the arguments bash accepts,
home rc files that redirect every shell into cash, and a `bash` alias
inside cash so `bash -c ...` from inside cash runs cash. provenance:
`docs/cash-provenance.md`.

the point is retention and routing, not impersonation for its own sake.
home persists across vm replacement; the machine layer (`/etc`, `/root`,
passwd) does not. anything that must survive lives in home and re-applies
itself. an agent that lands in any shell should land in cash, see that
it should check `casu orient`, and have its commands classified, gated,
and recorded — including when it explicitly asks for bash.

## current state, verified dec 29, 2026

- binary installs to `~/.local/bin/casu-shell`; root login shell is that
  path (passwd verified). retention hook `casu-shell-retention` polls
  every 300s, runtime-side, heals passwd, `/etc/shells`, and root ssh
  config on drift. proven by simulated replacement.
- posix reimplementation in go, slices 1–3: parser, pipelines,
  redirects, functions, if/for/while/case, heredoc, trap, job control,
  command substitution, arithmetic, glob. `-c` contract: zero output
  pollution on stdout, stderr only refusals/errors, sole exception the
  orient prompt injected into the first non-trivial command's buffered
  stdout until `casu orient` runs in the session.
- flag parsing today (`main.go`): `-c`, `-l`/`--login`, `-i`, `-s`,
  `--noprofile`, `--norc`, `--doctor`, `--version`/`-V`, `-h`/`--help`,
  combined short flags containing `l/i/x/e/u/s/c`, `-o` consuming its
  argument. login detected from argv[0] leading `-`.
- **gap, load-bearing:** `-e`, `-u`, and `-o <anything>` are accepted
  and silently ignored. only `-x`/`set -o xtrace` actually works. an
  agent running `bash -euo pipefail -c ...` against cash today gets
  none of the fail-fast semantics it asked for, with no signal. silent
  ignoring of execution-semantics flags is worse than refusing them.
- **gap:** `alias`/`unalias` are stub builtins returning success and
  doing nothing. the bash alias in this spec needs real alias support
  or a function.
- path shims `git`/`ssh`/`rm`/`scp`/`rsync` symlink to the binary in
  `~/.local/bin`; argv[0] dispatch runs the shim path. BASH_ENV hook at
  `~/.config/casu-shell/bash-env.sh` puts shims ahead on path — but
  `BASH_ENV` was empty in agent shells dec 29 evening, so activation
  is partially assumed, not proven.
- home rc today: `.bashrc` and `.profile` carry the BASH_ENV export
  and an interactive banner line. no `.bash_profile`, `.zshrc`, or
  `.casu-shellrc` exists yet.
- doctor smoke-pipeline fails when the session has no orient receipt:
  orient prompt injects into pipeline stdout (DOGFOOD.md, dec 29).

## 1. the cash binary

- install path `~/.local/bin/cash`. `casu-shell` remains as a symlink
  to the same binary (or vice versa); both names work indefinitely.
  argv[0] dispatch already exists for shims; extend it: `cash` and
  `casu-shell` are shell mode, `-cash`/`-casu-shell` login mode,
  shim names unchanged.
- login shell entry becomes `~/.local/bin/cash` in passwd and
  `/etc/shells`; `/bin/bash` stays in `/etc/shells` throughout so
  rollback is always one chsh. reinstall.sh installs both names,
  doctor.sh checks both, rollback.sh unchanged in shape.
- shims repoint to `cash`. shim behavior identical; only the target
  name changes, so refusal envelopes and logs can say cash.
- `--version` prints cash name + slice/version. `--help` prints the
  parity surface (section 2), not the current one-liner.
- nothing user-facing renames the project: repo, docs, casu registry,
  and specs stay casu-shell. cash is the binary, full stop.

## 2. bash argument parity

enumerate from `bash --help` (bash 5.2.21 on this vm) and the man bash
invocation section. every argument bash accepts, cash accepts, with
semantics per the table. three dispositions only: **implement** (real
semantics), **no-op** (accepted, documented reason it cannot or need
not apply), **refuse** (loud error, exit 2, naming the flag — never
silent). execution-semantics flags must implement; an agent relying
on fail-fast must get fail-fast.

### invocation forms

| form | disposition |
|---|---|
| `cash -c command [name [args...]]` | implement (exists; name→$0, args→positional) |
| `cash script-file [args...]` | implement (exists; $0=script, args positional) |
| `cash -s [args...]` | implement: read commands from stdin, args positional. today `-s` is accepted but positional args after it are not assigned — fix |
| `cash` (tty stdin) | implement (exists: interactive) |
| `cash` (piped stdin) | implement (exists: whole program) |
| `cash -- script [args...]` | implement (exists: `--` then script) |
| flags after script file | bash: they are positional params, not options. implement exactly that |
| `cash -` | bash: end of options, read stdin, remaining args positional. implement |
| argv[0] leading `-` | implement (exists: login) |
| argv[0] = `sh` | no `sh` symlink installed (oz, dec 29: scripts running as regular sh is fine; cash doesn't need to intercept everything). behavior if ever invoked as sh: posix mode flag set, shell mode otherwise. spec'd, not installed |

### long options

| flag | disposition |
|---|---|
| `--login` | implement (exists) |
| `--help` | implement: full parity usage to stdout, exit 0 |
| `--version` | implement (exists; cash name) |
| `--noprofile` | implement: skip profile sourcing in login mode (cash sources only `~/.casu-shellrc` today; once profile exists per section 3 interaction, this skips it) |
| `--norc` | implement: skip `~/.casu-shellrc` in interactive mode. today accepted, ignored — fix |
| `--rcfile file`, `--init-file file` | implement: source file instead of `~/.casu-shellrc` in interactive mode. missing file: bash warns and continues; match that |
| `--posix` | implement as mode flag: strict posix behaviors cash already mostly has (no structured-object rendering surprises in pipelines, `set -o posix` reflects it). exact behavioral deltas enumerated in build; flag must at minimum be queryable via `set -o` and `$-` |
| `--restricted` | refuse loudly for now (oz, dec 29: only intended users are agents; "loud refuse for now is fine"). exit 2 naming it. partial restricted mode is worse than none — implement full set only if a real consumer appears |
| `--verbose` | implement: same as `-v` |
| `--noediting` | no-op: cash line editing is basic scanner only; nothing to disable. documented |
| `--debug` | no-op with reason: bash internal debug build flag; cash has no equivalent build. accepted so scripts probing it don't die |
| `--debugger` | refuse: starts bashdb profile sourcing; no cash equivalent and silently skipping a debugger request misleads. exit 2 naming it |
| `--dump-po-strings`, `--dump-strings`, `-D` | implement minimal: print translatable strings in `$"..."` from the `-c` command or script, exit 0, don't execute. cash parser must at least find `$"..."` literals; if parser support isn't there, refuse loudly rather than print nothing |
| `--pretty-print` | refuse until parser can re-emit: bash prints parsed form of input. cash AST exists but no printer; silent wrong output is the failure mode. exit 2 naming it |

### short options (invocation and `set`)

bash accepts `-abefhkmnptuvxBCEHPT`, `-o name`, `+o name`, `+` forms
to turn off, combined in any order (`-euo pipefail`, `-lc`, `-xve`).
cash parses all of them in any combination, `-` and `+` forms, at
invocation and via the `set` builtin, with one shared options struct.
`$-` reflects current flags. `set -o` lists all options with on/off;
`set +o` lists them as set commands. unknown flag or option name:
bash errors; cash errors identically (stderr, exit 2 at invocation).

| flag | option name | disposition |
|---|---|---|
| `-a` | allexport | implement: created/modified vars auto-exported |
| `-b` | notify | no-op: job termination notices are interactive-only cosmetics; cash job control has no async notify. documented |
| `-e` | errexit | **implement, priority**: exit on non-zero command, with bash's exceptions (condition contexts, `&&`/`||` non-final, `!` negation, pipeline non-final unless pipefail). this is the flag agents rely on most |
| `-f` | noglob | implement: disable glob expansion |
| `-h` | hashall | no-op: cash does no command hashing; `hash` builtin stays stub. documented |
| `-k` | keyword | implement: assignment args anywhere placed in command environment |
| `-m` | monitor | implement as far as job control goes: enables job control messages; no process groups, so no tty handoff (existing limit, named) |
| `-n` | noexec | implement: parse, don't execute. syntax errors still reported. combined with `-c`/script/stdin |
| `-p` | privileged | implement: ignore ENV, no function import; turning off resets euid/egid where permitted. cash runs as root here; semantics still spec'd |
| `-t` | onecmd | implement: exit after one command |
| `-u` | nounset | **implement, priority**: unset variable expansion is an error, non-interactive shell exits. `${var:-}` forms exempt, as bash |
| `-v` | verbose | implement: print input lines as read, to stderr |
| `-x` | xtrace | implement (exists; verify PS4 handling, default `+ `) |
| `-B` | braceexpand | implement (oz, dec 29: "bash expansions and globs I definitely want to port over"). brace expansion `{a,b}`, `{1..10}` ported into parser; `-B`/`+B` toggle it as bash |
| `-C` | noclobber | implement: `>` refuses to overwrite existing file, `>|` overrides |
| `-E` | errtrace | implement: ERR trap inherited by functions/subshells |
| `-H` | histexpand | no-op: no `!` history expansion in cash; accepting and not expanding matches non-interactive bash, where it's off by default. interactive difference documented |
| `-P` | physical | implement: cd doesn't resolve symlinks logically; pwd -P behavior |
| `-T` | functrace | implement: DEBUG/RETURN traps inherited by functions |
| `-o pipefail` | pipefail | **implement, priority**: pipeline status is last non-zero stage |
| `-o posix` | posix | implement: same mode flag as `--posix` |
| `-o emacs`, `-o vi` | — | no-op: line editing modes; cash scanner is neither. documented |
| `-o history` | — | no-op until history exists; documented |
| `-o ignoreeof` | — | implement: interactive shell ignores EOF (needs N consecutive, bash default 10 via IGNOREEOF) |
| `-o interactive-comments` | — | implement: `#` comments in interactive input (likely already true; verify) |
| `-o nolog` | — | no-op: bash itself accepts and ignores it |
| `-O shopt_option`, `+O` | — | parse all shopt names bash 5.2 lists; implement the ones with execution semantics cash can honor (expand_aliases — see section 4; nullglob, failglob, dotglob, globstar, nocaseglob, extglob if parser supports; inherit_errexit; lastpipe; execfail), no-op documented for cosmetic/completion ones, refuse unknown names like bash. `shopt` builtin lists and sets them |
| `-i` | — | implement (exists: force interactive) |
| `-l` | — | implement (exists: login) |
| `-r` | — | refuse loudly: same as `--restricted` |
| `-D` | — | see dump-strings above |
| `-c`, `-s` | — | invocation only, above |

### parity tests

one test per table row, minimum, in the repo test suite, table-driven
where possible: invoke cash with the flag shape an agent would use,
assert exit code, stdout, stderr. errexit/nounset/pipefail get
behavioral tests with bash's exception cases, not just flag parsing.
a parity test that only checks "didn't crash" is not a parity test.
unknown-flag and unknown-option tests assert exit 2. `-c` zero-pollution
contract re-asserted under every flag combination that includes `-c`.

## 3. home rc redirect

every major shell's rc/profile in home consists of a guard and
`exec cash`, nothing else load-bearing:

- files: `.bashrc`, `.bash_profile`, `.profile`, `.zshrc`,
  `.zprofile`. (fish/ksh/tcsh not present on this vm; add if they
  ever are, same shape.)
- content shape: if already in cash (guard env var cash sets, e.g.
  `CASU_SHELL=1` exported to children), do nothing; if cash binary
  missing or not executable, fall through to the host shell with a
  one-line stderr note — a broken cash must never lock the agent out
  of every shell; otherwise `exec ~/.local/bin/cash "$@"`-equivalent
  preserving login/interactive nature (`-l` when the rc is a profile,
  `-i` when interactive rc). arguments the host shell was invoked
  with are not reliably visible from rc; login/interactive flags are
  the part that matters and rc kind encodes them.
- existing rc content (BASH_ENV export, cargo env, banner) migrates:
  environment setup cash needs goes in `~/.casu-shellrc`; BASH_ENV
  export stays for the bypass path (section 5). nothing silently
  dropped — migration lists each line's destination.
- non-interactive bash reads neither rc nor profile (BASH_ENV only),
  so rc redirect covers login + interactive entry. that is the entry
  a human or agent harness opening a shell uses. the `-c` spawn path
  is section 4/5 territory.
- rollback: delete or rename the rc files. one step, no machine-layer
  state involved. rollback script does exactly that and restores the
  pre-redirect rc content from a saved copy in home.
- retention hook: **demoted to backstop, not retired.** rc redirect
  makes login-shell retention non-load-bearing for entry, but passwd
  still pointing at cash is correct state, root ssh config still
  needs healing, and the hook is the only thing outside the blast
  radius that notices drift. it keeps healing; it stops being the
  mechanism entry depends on. revisit retirement after rc redirect
  survives one real vm replacement.

## 4. bash alias inside cash

- real alias support first: `alias name=value`, `alias` listing,
  `unalias`, expansion at parse time in command position, trailing
  space rule (alias value ending in space expands next word too).
  `expand_aliases` shopt controls it in non-interactive shells, as
  bash. function fallback only if alias expansion proves structurally
  hard in the parser — decision recorded in build, not assumed.
- `~/.casu-shellrc` (created by install if absent, never overwritten
  if present) contains `alias bash=cash`. agent inside cash running
  `bash -c '...'`, `bash -euo pipefail -c ...`, `bash script.sh`
  gets cash with full argument parity (section 2), commands
  classified/gated/recorded, orient state shared via session id.
- what the agent sees: bash-shaped behavior. refusals still surface
  as refusals with docs — the alias routes execution, it does not
  hide the gate. `--version` under the alias says cash; that honesty
  is deliberate, same as the shim refusal envelopes.
- `command bash`, `\bash`, and absolute `/bin/bash` bypass the alias,
  as in bash. named, not fought.

## 4b. gate at invocation, never mid-script

cash speaks before and after, never during (oz, dec 29). when an
agent runs `bash script.sh` or `bash -c ...`, cash classifies that
invocation, orients, checks transitions, then lets the script run
clean to completion: no prompts injected mid-script, no banner in
its stdout, no vetoes on line 47. a script is one unit of intent;
interrupting inside it breaks the impersonation and the script.
classification/gating/recording apply at the command line where the
script is run. this generalizes the section 6 pipeline rule.

## 5. known bypasses, named honestly

- runtime spawning `/bin/bash -c` by absolute path: nothing in home
  intercepts this. BASH_ENV would, if the runtime set it; it
  currently doesn't in agent shells. shims on PATH still catch
  git/ssh/rm/scp/rsync inside such a spawn if PATH order holds.
- `env -i`, explicit `PATH` reset, absolute paths to shimmed tools:
  bypass shims. accepted; the gate is routing, not a sandbox.
- scripts with `#!/bin/bash` shebangs execute real bash. accepted.
- closing the absolute-spawn bypass needs runtime cooperation
  (BASH_ENV set, or shell configurable). oz approved drafting that
  muse feedback ask dec 29; draft kept unsent pending his approval
  of wording. spec records it as the remaining gap.

## 6. orient injection and pipelines

folded in, same surface: orient prompt must not inject into pipeline
stdout. injection targets the first non-trivial command's buffered
stdout; when that command is a pipeline or structured-object output,
stdout is data another program consumes. rule: inject only when
stdout is a terminal-like surface or plain text command output;
skip pipelines and object-rendered output, deferring the prompt to
the next eligible command. doctor smoke-pipeline then passes with
or without receipt, and doctor.sh needs no special env. test:
fresh session, `ls | json` first command, stdout parses as json
with no prompt text; prompt appears on next plain command.

## 7. phased build order

each phase verifiable alone, rollback named per phase. language: go
(existing core), js extensions unchanged.

1. **options struct + errexit/nounset/pipefail.** shared invocation/
   `set` parsing, `$-`, `set -o` listing, the three priority
   semantics with bash exception cases, parity tests for them.
   rollback: revert commit; flags return to accepted-ignored (known
   bad, but prior state).
2. **remaining flag parity.** rest of section 2 table incl. shopt
   surface, brace expansion + glob porting, restricted mode loud
   refusal, dump-strings, pretty-print refusal. parity test per
   row. rollback: revert.
3. **cash binary name.** install both names, login shell + shims
   repoint, doctor/rollback updated, retention hook taught the new
   path. verify fresh login shell is cash, banner says check
   `casu orient`. rollback: chsh back, symlinks harmless left.
4. **alias support + casu-shellrc.** real aliases, install creates
   rc with `alias bash=cash` if absent. verify `bash -euo pipefail
   -c` inside cash gets semantics + gating. rollback: remove alias
   line; alias builtin stays.
5. **home rc redirect.** rc files per section 3, content migration,
   rollback script. verify login bash, interactive bash, login zsh
   (if present) all land in cash; broken-cash fallthrough tested by
   pointing guard at missing binary. rollback: delete rc files.
6. **orient pipeline fix** (section 6) — can land any time before
   phase 5 verification; listed last only because it's independent.
   rollback: revert; doctor failure returns, known.

## open questions

all four resolved by oz dec 29, 2026 seq: brace expansion + globs
implement; restricted mode loud refuse for now; no `sh` symlink,
scripts run as regular sh; muse feedback ask approved as draft,
filed only on oz's approval of wording. remaining unknowns are
empirical: rc redirect surviving a real vm replacement.
