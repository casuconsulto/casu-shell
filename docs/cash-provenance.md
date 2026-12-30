# cash spec — provenance

oz, dec 29, 2026 evening, daily summary blogs chat. his words:

- "any new shell should be running casu shell and it should say
  check casu orient"
- "just need to have it retain it as a login shell"
- home persists, machine layer doesn't: "you could set up a profile
  like a bash profile script in your home directory and anytime bash
  runs it could just automatically redirect to casu shell"
- "rc for every major shell that consists of nothing but exec casu
  shell... alias bash to casu shell... if one of the agents tries to
  run a bash command it'll just translate it to casu shell as an
  alias"
- alias inside casu-shellrc, agent running `bash -c` gets casu-shell
  thinking it's bash, commands classified/gated/recorded
- "we should call casu shell just cash" / "cash is the binary name,
  casu shell is the overarching name for the project, sort of like
  oil shell and OISH"
- "not just -c argument parity, full parity with all of the
  arguments that bash accepts"
- "spec it first"

tacitus framing, oz approved the whole by directing the spec:
retention hook demoted to backstop rather than retired; three
dispositions (implement / documented no-op / loud refuse) for parity
flags; orient pipeline fix folded in; phase order. open questions in
the spec body are genuinely open, not oz decisions.

verified during spec writing, not assumed: alias builtin is a stub
no-op; `-e`/`-u`/`-o` accepted and silently ignored, only xtrace
real; BASH_ENV empty in agent shells; no `.casu-shellrc` exists yet;
bash 5.2.21 argument surface enumerated from `bash --help` and
`help set` on this vm.
