# casu-shell BASH_ENV hook: bash non-interactive shells (exec tool)
# source $BASH_ENV. puts shims ahead on PATH and surfaces casu
# conventions once per state-changing class via DEBUG trap.
# install: export BASH_ENV=$HOME/.config/casu-shell/bash-env.sh
# (reinstall.sh copies this file there + ~/.bashrc/~/.profile lines).
# remaining bypass: runtime not setting BASH_ENV, env -i, absolute
# paths, non-bash shells — doctor shell_bypass detects recorded ones.
case ":$PATH:" in
  *":$HOME/.local/bin:"*) ;;
  *) PATH="$HOME/.local/bin:$PATH"; export PATH ;;
esac
_casu_bin="$HOME/.local/bin/cash"
[ -x "$_casu_bin" ] || _casu_bin="$HOME/.local/bin/casu-shell"
if [ -z "${CASU_SHELL_BASH_ENV:-}" ] && [ -x "$_casu_bin" ]; then
  CASU_SHELL_BASH_ENV=1; export CASU_SHELL_BASH_ENV
  declare -A _casu_surfaced=()
  _casu_debug_trap() {
    local cmd="$BASH_COMMAND" first class=""
    first="${cmd%%[[:space:]]*}"; first="${first##*/}"
    case "$first" in
      git) case " $cmd " in *" push "*) class=git-push ;; esac ;;
      ssh|scp|rsync) class=ssh ;;
      rm) class=rm ;;
    esac
    if [ -n "$class" ] && [ -z "${_casu_surfaced[$class]:-}" ]; then
      _casu_surfaced[$class]=1
      "$_casu_bin" surface "$class" 2>/dev/null || true
    fi
  }
  trap '_casu_debug_trap' DEBUG
fi
