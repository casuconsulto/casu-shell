#!/bin/sh
# casu-shell rollback: restore /bin/bash as login shell (one chsh;
# /bin/bash is kept in /etc/shells throughout for exactly this)
# and undo the home rc redirect (phase 5): restore pre-redirect
# rc copies from ~/.config/casu-shell/rc-backup/, delete rc files
# that did not exist before the redirect (rc-backup/absent).
# cash/casu-shell binaries, shims, /etc/shells entries, and the
# rc-backup itself are kept (harmless left), so reinstall.sh
# re-applies cleanly. refuses to chsh if /bin/bash is missing
# (lockout guard).
#
# overrides: CASU_SHELL_USER, CASU_SHELL_HOME (home the rc files
# live in; default /home/hatch when present, else $HOME).
# flags: --dry-run, --rc-only (restore rc only, leave login
# shell).
set -eu

if [ -n "${CASU_SHELL_USER:-}" ]; then
  target_user=$CASU_SHELL_USER
elif [ "$(id -u)" = "0" ]; then
  target_user=root
else
  target_user=$(id -un)
fi

if [ -n "${CASU_SHELL_HOME:-}" ]; then
  rc_home=$CASU_SHELL_HOME
elif [ -d /home/hatch ]; then
  rc_home=/home/hatch
else
  rc_home=${HOME:-/home/hatch}
fi

dry_run=0
rc_only=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=1 ;;
    --rc-only) rc_only=1 ;;
    *) echo "rollback: unknown flag $arg" >&2; exit 2 ;;
  esac
done

# --- rc redirect undo (phase 5) ---
backup_dir=$rc_home/.config/casu-shell/rc-backup
for name in .bashrc .bash_profile .profile .zshrc .zprofile; do
  file=$rc_home/$name
  if [ -e "$backup_dir/$name" ]; then
    if [ "$dry_run" = "1" ]; then
      echo "rollback: dry-run, would restore $file from $backup_dir/$name"
    else
      cp -p "$backup_dir/$name" "$file"
      echo "rollback: restored $file from pre-redirect copy"
    fi
  elif [ -f "$backup_dir/absent" ] && grep -qx "$name" "$backup_dir/absent"; then
    if [ "$dry_run" = "1" ]; then
      echo "rollback: dry-run, would delete $file (absent before redirect)"
    else
      rm -f "$file"
      echo "rollback: deleted $file (absent before redirect)"
    fi
  elif [ -f "$file" ] && grep -q '^# >>> casu-shell rc redirect' "$file"; then
    # redirect present but no backup record: the file is ours,
    # deleting it is the one-step rollback (spec section 3)
    if [ "$dry_run" = "1" ]; then
      echo "rollback: dry-run, would delete $file (redirect, no backup)"
    else
      rm -f "$file"
      echo "rollback: deleted $file (redirect, no backup copy)"
    fi
  else
    echo "rollback: $file has no redirect/backup, left alone"
  fi
done

if [ "$rc_only" = "1" ]; then
  echo "rollback: rc-only done, login shell untouched"
  exit 0
fi

# --- login shell back to /bin/bash ---
if [ ! -x /bin/bash ]; then
  echo "rollback: /bin/bash missing or not executable, refusing chsh" >&2
  exit 1
fi

current_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
echo "rollback: $target_user login shell is $current_shell"

if [ "$current_shell" = "/bin/bash" ]; then
  echo "rollback: login shell already /bin/bash"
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
