#!/bin/sh
# casu-shell doctor: verify cash binary + casu-shell symlink (same
# binary, both names), /etc/shells, passwd login shell = cash,
# home rc redirect (phase 5), -c stdout cleanliness, and refusal
# surface. exit 1 on any FAIL.
# overrides: CASU_SHELL_BIN (the cash path), CASU_SHELL_USER,
# CASU_SHELL_HOME (home the rc files live in).
set -u

if [ -n "${CASU_SHELL_BIN:-}" ]; then
  bin=$CASU_SHELL_BIN
elif [ -d /home/hatch ]; then
  bin=/home/hatch/.local/bin/cash
else
  bin=$HOME/.local/bin/cash
fi
alias_bin=$(dirname -- "$bin")/casu-shell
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
[ -x "$alias_bin" ] && [ "$alias_bin" -ef "$bin" ]
check casu-shell-symlink $? "$alias_bin -> $bin (same binary)"
grep -qx "$bin" /etc/shells 2>/dev/null; check shells-entry $? "$bin in /etc/shells"
grep -qx "$alias_bin" /etc/shells 2>/dev/null
check shells-entry-casu-shell $? "$alias_bin in /etc/shells"
[ -x /bin/bash ] && grep -qx /bin/bash /etc/shells 2>/dev/null
check rollback-shell $? "/bin/bash present and in /etc/shells"

if [ -n "${CASU_SHELL_HOME:-}" ]; then
  rc_home=$CASU_SHELL_HOME
elif [ -d /home/hatch ]; then
  rc_home=/home/hatch
else
  rc_home=$HOME
fi
rc_file=${CASU_SHELL_RC:-$rc_home/.casu-shellrc}
[ -f "$rc_file" ] && grep -qx 'alias bash=cash' "$rc_file" 2>/dev/null
check alias-bash-cash $? "$rc_file contains alias bash=cash"
[ -f "$rc_file" ] && grep -q '^# >>> casu-shell migrated env' "$rc_file" 2>/dev/null
check migrated-env $? "$rc_file contains migrated env block (phase 5)"

# phase 5: rc redirect present in every shell rc/profile, with
# the exec flag its kind preserves (-i interactive, -l profile)
for pair in .bashrc:-i .bash_profile:-l .profile:-l .zshrc:-i .zprofile:-l; do
  name=${pair%%:*}
  flag=${pair##*:}
  file=$rc_home/$name
  ok=1
  if [ -f "$file" ] \
    && grep -q '^# >>> casu-shell rc redirect' "$file" \
    && grep -q '^# <<< casu-shell rc redirect' "$file" \
    && grep -qF "exec \"\$HOME/.local/bin/cash\" $flag" "$file"; then
    ok=0
  fi
  check "rc-redirect-$name" $ok "$file guard + exec cash $flag"
done
backup_dir=$rc_home/.config/casu-shell/rc-backup
[ -d "$backup_dir" ] && [ -n "$(ls -A "$backup_dir" 2>/dev/null)" ]
check rc-backup $? "$backup_dir holds pre-redirect rc copies/absent list"

login_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
[ "$login_shell" = "$bin" ]; check passwd-login-shell $? "$target_user shell=$login_shell"

if [ -x "$bin" ]; then
  out=$("$bin" --version 2>/dev/null)
  case "$out" in cash*) ok=0 ;; *) ok=1 ;; esac
  check version-cash $ok "--version=[$out]"
  out=$("$alias_bin" --version 2>/dev/null)
  case "$out" in cash*) ok=0 ;; *) ok=1 ;; esac
  check version-casu-shell $ok "casu-shell --version=[$out]"
  out=$("$bin" --help 2>/dev/null | head -1)
  case "$out" in *cash*) ok=0 ;; *) ok=1 ;; esac
  check help-cash $ok "--help first line=[$out]"
  for shim in git ssh rm scp rsync; do
    shim_path=$(dirname -- "$bin")/$shim
    [ "$shim_path" -ef "$bin" ] || break
  done
  [ "$shim_path" -ef "$bin" ]
  check shims-cash $? "git/ssh/rm/scp/rsync -> cash"
  out=$("$bin" -c 'echo casu-shell-ok' 2>/tmp/casu-shell-doctor-err.$$)
  code=$?
  err=$(cat /tmp/casu-shell-doctor-err.$$); rm -f /tmp/casu-shell-doctor-err.$$
  [ "$code" = "0" ] && [ "$out" = "casu-shell-ok" ] && [ -z "$err" ]
  check smoke-c $? "stdout=[$out] stderr=[$err] exit=$code"

  out=$("$bin" -c 'echo a; echo b | count' 2>/dev/null)
  [ "$out" = "a
1" ] && ok=0 || ok=1
  check smoke-pipeline $ok "stdout=[$out]"

  # phase 6: same, fresh session with no orient receipt: pipeline
  # stdout still clean (prompt defers, never injects into it)
  smoke_dir=$(mktemp -d /tmp/cash-doctor.XXXXXX)
  out=$(CASU_SHELL_ORIENT= CASU_SHELL_SESSION_ID="doctor-smoke-$$" \
    CASU_SHELL_ORIENT_SESSION_DIR="$smoke_dir" \
    "$bin" -c 'echo a; echo b | count' 2>/dev/null)
  [ "$out" = "a
1" ] && ok=0 || ok=1
  check smoke-pipeline-no-receipt $ok "stdout=[$out]"
  # and the deferred prompt lands on the next plain command
  out=$(CASU_SHELL_ORIENT= CASU_SHELL_SESSION_ID="doctor-smoke-$$" \
    CASU_SHELL_ORIENT_SESSION_DIR="$smoke_dir" \
    "$bin" -c 'ls /' 2>/dev/null)
  rm -rf "$smoke_dir"
  case "$out" in *'run: casu orient'*) ok=0 ;; *) ok=1 ;; esac
  check smoke-orient-deferred $ok "next plain command carries prompt"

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
