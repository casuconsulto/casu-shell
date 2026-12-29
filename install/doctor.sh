#!/bin/sh
# casu-shell doctor: verify binary, /etc/shells, passwd login shell,
# -c stdout cleanliness, and refusal surface. exit 1 on any FAIL.
# overrides: CASU_SHELL_BIN, CASU_SHELL_USER.
set -u

if [ -n "${CASU_SHELL_BIN:-}" ]; then
  bin=$CASU_SHELL_BIN
elif [ -d /home/hatch ]; then
  bin=/home/hatch/.local/bin/casu-shell
else
  bin=$HOME/.local/bin/casu-shell
fi
target_user=${CASU_SHELL_USER:-root}

fail=0
check() {
  name=$1; ok=$2; detail=$3
  if [ "$ok" = "0" ]; then
    echo "ok $name $detail"
  else
    echo "FAIL $name $detail"
    fail=1
  fi
}

[ -x "$bin" ]; check binary $? "$bin executable"
grep -qx "$bin" /etc/shells 2>/dev/null; check shells-entry $? "$bin in /etc/shells"
[ -x /bin/bash ] && grep -qx /bin/bash /etc/shells 2>/dev/null
check rollback-shell $? "/bin/bash present and in /etc/shells"

login_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
[ "$login_shell" = "$bin" ]; check passwd-login-shell $? "$target_user shell=$login_shell"

if [ -x "$bin" ]; then
  out=$("$bin" -c 'echo casu-shell-ok' 2>/tmp/casu-shell-doctor-err.$$)
  code=$?
  err=$(cat /tmp/casu-shell-doctor-err.$$); rm -f /tmp/casu-shell-doctor-err.$$
  [ "$code" = "0" ] && [ "$out" = "casu-shell-ok" ] && [ -z "$err" ]
  check smoke-c $? "stdout=[$out] stderr=[$err] exit=$code"

  out=$("$bin" -c 'echo a; echo b | count' 2>/dev/null)
  [ "$out" = "a
1" ] && ok=0 || ok=1
  check smoke-pipeline $ok "stdout=[$out]"

  # refusal: red doctor state file, deny envelope on stdout, exit 126
  state=$(mktemp /tmp/casu-shell-red.XXXXXX.json)
  printf '{"doctor":"red","tx":"none"}' > "$state"
  out=$(CASU_SHELL_STATE_FILE=$state "$bin" -c 'git push origin main' 2>/tmp/casu-shell-doctor-err.$$)
  code=$?
  err=$(cat /tmp/casu-shell-doctor-err.$$); rm -f /tmp/casu-shell-doctor-err.$$ "$state"
  [ "$code" = "126" ] && case "$out" in *'"decision":"deny"'*) true;; *) false;; esac
  check refusal-envelope $? "stdout=[$out] exit=$code stderr=[$err]"
fi

if [ "$fail" = "0" ]; then
  echo "doctor: all ok"
else
  echo "doctor: FAILURES above" >&2
fi
exit $fail
