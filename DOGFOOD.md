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

## 2026-12-29T03:03:05-06:00 [open] exec tool runs bash not login shell, casu/count/friction not on PATH
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T03:03:08-06:00 [open] semicolon in friction note parsed as separator, note truncated and tail executed as command
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T09:05:07Z [open] test-note-xyz
- last: `pwd` (class read, exit 0, cwd /tmp/shelltest)
- doctor: ok · tx: open

## 2026-12-29T09:26:46Z [open] exec PATH lacks ~/.local/bin and BASH_ENV unset by runtime: shims only bind when hook exported, remaining bypass named
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T09:26:46Z [open] absolute-path git push classified read before shim slice, basename classify fixed
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T09:29:47Z [open] orient experiment: fresh agent preliminary --help/echo consumed once-daily orient prompt, agent never ran casu orient
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T09:29:47Z [open] rm surfaced direction conventions not code/git, class-to-type mapping wrong
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T09:29:47Z [open] git status output garbled interleaved in casu-shell, set -x no trace
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T09:35:46Z [fixed 2026-12-29] ls -la enricher renders each field on own line, unreadable in orient retest
- last: `(none this session)` (class none, exit 0, cwd /home/hatch)
- doctor: ok · tx: open

## 2026-12-29T22:50:46Z [open] launch banner stdout test: fresh agent mentioned banner twice, did not run casu orient, finished task; exec.pre injection agent did run orient
- last: `(none this session)` (class none, exit 0, cwd /home/hatch/workspace/casu-shell)
- doctor: ok · tx: open

## 2026-12-30T03:09:56Z [fixed 2026-12-29] install doctor smoke-pipeline FAILs when session has no orient receipt: orient prompt injected into pipeline stdout
- last: `(none this session)` (class none, exit 0, cwd /home/hatch/workspace/casu-shell)
- doctor: ok · tx: open
- note: breaks doctor.sh -c cleanliness expectation; doctor should set CASU_SHELL_ORIENT=0 or injection should skip pipelines (found during retention wiring dec 29)
- fixed phase 6: injection skips pipeline/structured stdout and defers to next plain command; doctor smoke-pipeline + smoke-pipeline-no-receipt green without special env
