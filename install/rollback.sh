#!/bin/sh
# casu-shell rollback: restore /bin/bash as login shell (one chsh;
# /bin/bash is kept in /etc/shells throughout for exactly this).
# cash/casu-shell binaries, shims, and /etc/shells entries are kept
# (harmless left), so reinstall.sh re-applies cleanly. refuses to
# run if /bin/bash is missing (lockout guard).
#
# overrides: CASU_SHELL_USER. flags: --dry-run.
set -eu

if [ -n "${CASU_SHELL_USER:-}" ]; then
  target_user=$CASU_SHELL_USER
elif [ "$(id -u)" = "0" ]; then
  target_user=root
else
  target_user=$(id -un)
fi

dry_run=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=1 ;;
    *) echo "rollback: unknown flag $arg" >&2; exit 2 ;;
  esac
done

if [ ! -x /bin/bash ]; then
  echo "rollback: /bin/bash missing or not executable, refusing" >&2
  exit 1
fi

current_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
echo "rollback: $target_user login shell is $current_shell"

if [ "$current_shell" = "/bin/bash" ]; then
  echo "rollback: already /bin/bash, nothing to do"
  exit 0
fi

if [ "$dry_run" = "1" ]; then
  echo "rollback: dry-run, would run: chsh -s /bin/bash $target_user"
  exit 0
fi

# /bin/bash must be a valid shell before chsh will accept it
if ! grep -qx /bin/bash /etc/shells 2>/dev/null; then
  if [ -w /etc/shells ]; then
    echo /bin/bash >> /etc/shells
  elif command -v sudo >/dev/null 2>&1; then
    echo /bin/bash | sudo tee -a /etc/shells >/dev/null
  fi
fi

if command -v chsh >/dev/null 2>&1 && chsh -s /bin/bash "$target_user" 2>/dev/null; then
  :
elif command -v usermod >/dev/null 2>&1; then
  usermod -s /bin/bash "$target_user"
else
  echo "rollback: chsh/usermod unavailable or failed" >&2
  exit 1
fi

new_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
if [ "$new_shell" != "/bin/bash" ]; then
  echo "rollback: did not take: $target_user shell=$new_shell" >&2
  exit 1
fi
echo "rollback: $target_user login shell restored to /bin/bash (was $current_shell)"
