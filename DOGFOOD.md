# casu-shell dogfood friction log

oz, 2026-12-29: dogfood the hell out of it, keep notes as friction
is noticed, build it up over time.

discipline:

- log in the moment, not from memory later: `friction <note>` in
  casu-shell appends a timestamped entry with last-command context
  (command, class, exit, cwd, doctor, tx). one line is enough;
  context carries the rest.
- friction = anything that made the shell worse than bash/zsh for
  that command: wrong output, missing posix behavior, slow, noisy,
  surprising refusal, enrichment wrong or absent, workaround needed.
  also log wins worth keeping (`friction win: ...`) so fixes don't
  regress them.
- weekly review (surfaced in casu doctor/dashboard counts, review
  due when open entries age past 7 days): triage open entries,
  fix or file, flip status `[open]` -> `[fixed YYYY-MM-DD]` /
  `[wontfix YYYY-MM-DD]` with a one-line outcome under the entry.
  entries are never deleted; this file is the dogfood record.
- `casu friction list|count|review` reads the same log from casu;
  `friction list|count|review` inside the shell.

entry format:

    ## 2026-12-29T02:30:00-06:00 [open] <note>
    - last: `git push` (class git-push, exit 126, cwd /home/hatch/workspace/casu)
    - doctor: ok · tx: none

## entries

## 2026-12-29T08:28:28Z [open] job control has no process groups or tty foreground handoff yet
- last: `jobs` (class read, exit 0, cwd /home/hatch/workspace/casu-shell)
- doctor: ok · tx: open

## 2026-12-29T08:28:30Z [open] friction log output renders tab-joined object row in -c, sentence would read better
- last: `(none this session)` (class none, exit 0, cwd /home/hatch/workspace/casu)
- doctor: ok · tx: open
