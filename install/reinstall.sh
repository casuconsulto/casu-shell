#!/bin/sh
# casu-shell canonical reinstall: idempotent, vm-replacement safe.
# rebuild (static go) + install cash binary (casu-shell symlink to
# the same binary, both names indefinitely) + /etc/shells entries +
# chsh to cash + home rc redirect (phase 5: .bashrc/.bash_profile/
# .profile/.zshrc/.zprofile guard + exec cash, marker-delimited,
# pre-redirect copies saved for rollback). /bin/bash stays in
# /etc/shells throughout: rollback always possible via
# install/rollback.sh (chsh /bin/bash + restore rc).
#
# overrides: CASU_SHELL_BIN (the cash path), CASU_SHELL_USER,
# CASU_SHELL_HOME (home the rc files live in; default /home/hatch
# when present, else $HOME), GO_VERSION.
# flags: --no-chsh (build+install+shells+rc, leave login shell),
# --rc-only (rc redirect + casu-shellrc + BASH_ENV hook only; no
# build, no chsh, no /etc/shells).
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_dir=$(dirname -- "$script_dir")

if [ -n "${CASU_SHELL_BIN:-}" ]; then
  bin=$CASU_SHELL_BIN
elif [ -d /home/hatch ]; then
  bin=/home/hatch/.local/bin/cash
else
  bin=$HOME/.local/bin/cash
fi
alias_bin=$(dirname -- "$bin")/casu-shell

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

no_chsh=0
rc_only=0
for arg in "$@"; do
  case "$arg" in
    --no-chsh) no_chsh=1 ;;
    --rc-only) rc_only=1 ;;
    *) echo "reinstall: unknown flag $arg" >&2; exit 2 ;;
  esac
done

# --- home rc redirect (phase 5, docs/cash.md section 3) ---
# every shell entry lands in cash. guard: CASU_SHELL=1 (exported
# by cash to children) = already in cash, do nothing. cash binary
# missing/not executable: fall through to the host shell with a
# one-line stderr note, never lock the agent out. -c commands and
# scripts are never hijacked: the command must run (that spawn
# path is the named bypass, section 5; bash -c reads no rc at
# all, bash -lc reads profile, so the guard checks $- for c and
# $0 for a shell name). .profile is sh's file: dash -lc shows
# neither c in $- nor an execution-string var, so .profile only
# redirects interactive/stdin entry ($- has i or s).
# existing rc content is preserved below the marker block (it
# becomes the fallthrough/bypass path); env cash needs is also
# appended to ~/.casu-shellrc (install_casu_shellrc). rollback:
# install/rollback.sh restores pre-redirect copies from
# ~/.config/casu-shell/rc-backup/ (absent files listed in
# rc-backup/absent, deleted on rollback).
emit_rc_block() {
  kind=$1
  cat <<'EOF'
# >>> casu-shell rc redirect (cash phase 5) >>>
# every shell entry lands in cash (docs/cash.md section 3).
# guard: CASU_SHELL=1 (exported by cash to children) means
# already in cash: do nothing. cash missing/not executable:
# fall through to this host shell, never lock the agent out.
# -c commands and scripts are never hijacked (the command must
# run; that spawn path is the named bypass, section 5).
# rollback: install/rollback.sh restores the pre-redirect rc
# from ~/.config/casu-shell/rc-backup/.
if [ -z "${CASU_SHELL:-}" ] && [ -z "${ZSH_EXECUTION_STRING:-}" ]; then
  case "$-" in
    *c*) ;;
EOF
  case "$kind" in
    profile) echo '    *)' ;;
    profile-sh) echo '    *i*|*s*)' ;;
    interactive) echo '    *i*)' ;;
  esac
  cat <<'EOF'
      case "$0" in
        bash|-bash|*/bash|zsh|-zsh|*/zsh|sh|-sh|*/sh)
          if [ -x "$HOME/.local/bin/cash" ]; then
EOF
  case "$kind" in
    interactive)
      echo '            exec "$HOME/.local/bin/cash" -i' ;;
    *)
      cat <<'EOF'
            case "$-" in
              *i*) exec "$HOME/.local/bin/cash" -li ;;
              *) exec "$HOME/.local/bin/cash" -l ;;
            esac
EOF
      ;;
  esac
  cat <<'EOF'
          elif [ -z "${_casu_rc_noted:-}" ]; then
            _casu_rc_noted=1
            echo "casu-shell: $HOME/.local/bin/cash missing/not executable; staying in host shell" >&2
          fi
          ;;
      esac
      ;;
  esac
fi
# <<< casu-shell rc redirect <<<
EOF
}

write_rc() {
  name=$1
  kind=$2
  file=$rc_home/$name
  backup_dir=$rc_home/.config/casu-shell/rc-backup
  mkdir -p "$rc_home" "$backup_dir"
  tmp=$(mktemp "$rc_home/.casu-rc.XXXXXX")
  if [ -e "$file" ]; then
    if grep -q '^# >>> casu-shell rc redirect' "$file"; then
      if ! grep -q '^# <<< casu-shell rc redirect' "$file"; then
        echo "reinstall: $file has redirect begin marker without end marker, refusing to touch it" >&2
        rm -f "$tmp"
        return 1
      fi
      # already redirected: pre-redirect backup (if any) stays the
      # rollback truth; never back up the redirect version
    else
      if [ ! -e "$backup_dir/$name" ]; then
        cp -p "$file" "$backup_dir/$name"
        echo "reinstall: saved pre-redirect $file to $backup_dir/$name"
      fi
      if [ -f "$backup_dir/absent" ] && grep -qx "$name" "$backup_dir/absent"; then
        grep -vx "$name" "$backup_dir/absent" > "$tmp.absent" || true
        mv "$tmp.absent" "$backup_dir/absent"
      fi
    fi
    # marker block first, existing content preserved below it
    # (fallthrough/bypass path); old marker block stripped.
    # one migration rewrite: unguarded cargo-env sourcing becomes
    # guarded in place — dash treats `. missing-file` as fatal
    # (exit 2, command never runs), bash does not; fallthrough
    # must never kill the host shell. exact-line match only.
    {
      emit_rc_block "$kind"
      awk '/^# >>> casu-shell rc redirect/{skip=1;next}
           /^# <<< casu-shell rc redirect/{skip=0;next}
           skip{next}
           $0 == ". \"$HOME/.cargo/env\""{
             print "[ -f \"$HOME/.cargo/env\" ] && . \"$HOME/.cargo/env\""; next}
           $0 == ". \"/home/hatch/workspace/.rust/cargo/env\""{
             print "[ -f \"/home/hatch/workspace/.rust/cargo/env\" ] && . \"/home/hatch/workspace/.rust/cargo/env\""; next}
           {print}' "$file"
    } > "$tmp"
  else
    touch "$backup_dir/absent"
    grep -qx "$name" "$backup_dir/absent" || echo "$name" >> "$backup_dir/absent"
    {
      emit_rc_block "$kind"
      if [ "$name" = ".bash_profile" ]; then
        # fallthrough parity: bash login read .profile (cargo env)
        # before .bash_profile existed; keep it reachable here
        cat <<'EOF'
[ -f "$HOME/.cargo/env" ] && . "$HOME/.cargo/env"
[ -f "/home/hatch/workspace/.rust/cargo/env" ] && . "/home/hatch/workspace/.rust/cargo/env"
EOF
      fi
    } > "$tmp"
  fi
  # BASH_ENV export stays for the bypass/fallthrough path
  if ! grep -q 'casu-shell/bash-env.sh' "$tmp"; then
    echo 'export BASH_ENV="$HOME/.config/casu-shell/bash-env.sh"' >> "$tmp"
  fi
  chmod 0644 "$tmp"
  mv "$tmp" "$file"
  echo "reinstall: rc redirect in $file ($kind)"
}

install_rc_redirect() {
  write_rc .bashrc interactive
  write_rc .bash_profile profile
  write_rc .profile profile-sh
  write_rc .zshrc interactive
  write_rc .zprofile profile
}

install_bash_env_hook() {
  bash_env_dir=$rc_home/.config/casu-shell
  mkdir -p "$bash_env_dir"
  cp "$script_dir/bash-env.sh" "$bash_env_dir/bash-env.sh"
  echo "reinstall: BASH_ENV hook at $bash_env_dir/bash-env.sh (runtime must export BASH_ENV for exec-tool shells)"
}

# --- ~/.casu-shellrc: alias bash=cash (phase 4) + migrated env
# (phase 5). created only if absent, never overwritten; the
# migrated-env block is appended once (marker), alias untouched.
# env cash needs lives here because cash sources only this file:
# BASH_ENV so child bash -c gets the shim hook, cargo env for
# rust PATH (guarded, absent is fine; order as in old .profile).
install_casu_shellrc() {
  rc_file=${CASU_SHELL_RC:-$rc_home/.casu-shellrc}
  if [ -e "$rc_file" ]; then
    echo "reinstall: $rc_file exists, alias left untouched"
  else
    cat > "$rc_file" <<'EOF'
# casu-shell rc (cash): sourced by login/interactive cash only.
# bash inside cash routes to cash with full argument parity;
# command bash, \bash, and /bin/bash bypass, as in bash.
shopt -s expand_aliases
alias bash=cash
EOF
    echo "reinstall: created $rc_file (alias bash=cash)"
  fi
  if grep -q '^# >>> casu-shell migrated env' "$rc_file"; then
    echo "reinstall: migrated env already in $rc_file"
  else
    cat >> "$rc_file" <<'EOF'
# >>> casu-shell migrated env (cash phase 5) >>>
# from pre-redirect .profile/.bashrc: env cash needs, since
# cash sources only this file. BASH_ENV so child bash -c gets
# the shim hook; cargo env for rust PATH (guarded: absent ok).
export BASH_ENV="$HOME/.config/casu-shell/bash-env.sh"
[ -f "$HOME/.cargo/env" ] && . "$HOME/.cargo/env"
[ -f "/home/hatch/workspace/.rust/cargo/env" ] && . "/home/hatch/workspace/.rust/cargo/env"
# <<< casu-shell migrated env <<<
EOF
    echo "reinstall: appended migrated env to $rc_file"
  fi
}

if [ "$rc_only" = "1" ]; then
  install_bash_env_hook
  install_rc_redirect
  install_casu_shellrc
  echo "reinstall: rc-only done. rollback: $script_dir/rollback.sh --rc-only"
  exit 0
fi

# --- find or bootstrap go ---
go_bin=""
for cand in "$(command -v go 2>/dev/null || true)" \
            "$HOME/.local/go/bin/go" \
            /home/hatch/.local/go/bin/go \
            /usr/local/go/bin/go; do
  if [ -n "$cand" ] && [ -x "$cand" ]; then
    go_bin=$cand
    break
  fi
done
if [ -z "$go_bin" ]; then
  go_version=${GO_VERSION:-1.23.4}
  case "$(uname -m)" in
    x86_64) go_arch=amd64 ;;
    aarch64|arm64) go_arch=arm64 ;;
    *) echo "reinstall: unsupported arch $(uname -m) for go bootstrap" >&2; exit 1 ;;
  esac
  go_home=${HOME:-/home/hatch}
  echo "reinstall: go not found, bootstrapping go$go_version to $go_home/.local/go"
  tmp_tgz=$(mktemp /tmp/go.XXXXXX.tgz)
  url="https://go.dev/dl/go${go_version}.linux-${go_arch}.tar.gz"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$tmp_tgz" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$tmp_tgz" "$url"
  else
    echo "reinstall: need curl or wget to bootstrap go" >&2
    exit 1
  fi
  mkdir -p "$go_home/.local"
  rm -rf "$go_home/.local/go"
  tar -C "$go_home/.local" -xzf "$tmp_tgz"
  rm -f "$tmp_tgz"
  go_bin=$go_home/.local/go/bin/go
fi
echo "reinstall: using $go_bin ($("$go_bin" version))"

# --- build static + install ---
mkdir -p "$(dirname -- "$bin")"
tmp_bin=$(mktemp "$(dirname -- "$bin")/.cash.XXXXXX")
trap 'rm -f "$tmp_bin"' EXIT
(cd "$repo_dir" && CGO_ENABLED=0 "$go_bin" build -trimpath -ldflags '-s -w' -o "$tmp_bin" .)
chmod 0755 "$tmp_bin"
mv "$tmp_bin" "$bin"
trap - EXIT
ln -sf "$bin" "$alias_bin"
echo "reinstall: installed $bin (casu-shell -> cash: $alias_bin)"

# --- /etc/shells entry (keep /bin/bash) ---
ensure_shells_entry() {
  entry=$1
  if grep -qx "$entry" /etc/shells 2>/dev/null; then
    return 0
  fi
  if [ -w /etc/shells ]; then
    echo "$entry" >> /etc/shells
  elif command -v sudo >/dev/null 2>&1; then
    echo "$entry" | sudo tee -a /etc/shells >/dev/null
  else
    echo "reinstall: cannot write /etc/shells (need root/sudo) for $entry" >&2
    return 1
  fi
  echo "reinstall: added $entry to /etc/shells"
}
[ -x /bin/bash ] && ensure_shells_entry /bin/bash
ensure_shells_entry "$bin"
ensure_shells_entry "$alias_bin"

# --- chsh ---
current_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
if [ "$no_chsh" = "1" ]; then
  echo "reinstall: --no-chsh, login shell for $target_user stays $current_shell"
elif [ "$current_shell" = "$bin" ]; then
  echo "reinstall: login shell for $target_user already $bin"
else
  if command -v chsh >/dev/null 2>&1 && chsh -s "$bin" "$target_user" 2>/dev/null; then
    :
  elif command -v usermod >/dev/null 2>&1; then
    usermod -s "$bin" "$target_user"
  else
    echo "reinstall: chsh/usermod unavailable or failed" >&2
    exit 1
  fi
  new_shell=$(awk -F: -v u="$target_user" '$1==u{print $7}' /etc/passwd)
  if [ "$new_shell" != "$bin" ]; then
    echo "reinstall: chsh did not take: $target_user shell=$new_shell" >&2
    exit 1
  fi
  echo "reinstall: login shell for $target_user: $current_shell -> $bin"
fi

# --- PATH shims + BASH_ENV hook + rc redirect + casu-shellrc ---
bin_dir=$(dirname -- "$bin")
for shim in git ssh rm scp rsync; do
  ln -sf "$bin" "$bin_dir/$shim"
done
echo "reinstall: shims git/ssh/rm/scp/rsync -> cash ($bin) in $bin_dir"
install_bash_env_hook
install_rc_redirect
install_casu_shellrc

# --- verify ---
if [ "$no_chsh" = "1" ]; then
  CASU_SHELL_BIN=$bin "$bin" -c 'echo casu-shell-ok'
else
  CASU_SHELL_BIN=$bin CASU_SHELL_USER=$target_user CASU_SHELL_HOME=$rc_home "$script_dir/doctor.sh"
fi
echo "reinstall: done. rollback: $script_dir/rollback.sh"
