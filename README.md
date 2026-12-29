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

not login shell yet. posix completeness, js extension protocol, casu doctor/tx wiring are later slices.
