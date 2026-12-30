#!/bin/sh
# casu-shell canonical reinstall: idempotent, vm-replacement safe.
# rebuild (static go) + install cash binary (casu-shell symlink to
# the same binary, both names indefinitely) + /etc/shells entries +
# chsh to cash. /bin/bash stays in /etc/shells throughout: rollback
# always possible via install/rollback.sh (chsh /bin/bash).
#
# overrides: CASU_SHELL_BIN (the cash path), CASU_SHELL_USER,
# GO_VERSION.
# flags: --no-chsh (build+install+shells only, leave login shell).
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

no_chsh=0
for arg in "$@"; do
  case "$arg" in
    --no-chsh) no_chsh=1 ;;
    *) echo "reinstall: unknown flag $arg" >&2; exit 2 ;;
  esac
done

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

# --- PATH shims + BASH_ENV (exec-tool bash bypass binding) ---
bin_dir=$(dirname -- "$bin")
for shim in git ssh rm scp rsync; do
  ln -sf "$bin" "$bin_dir/$shim"
done
echo "reinstall: shims git/ssh/rm/scp/rsync -> cash ($bin) in $bin_dir"
bash_env_dir="${HOME:-/home/hatch}/.config/casu-shell"
mkdir -p "$bash_env_dir"
cp "$script_dir/bash-env.sh" "$bash_env_dir/bash-env.sh"
for rc in "${HOME:-/home/hatch}/.bashrc" "${HOME:-/home/hatch}/.profile"; do
  touch "$rc"
  grep -q 'casu-shell/bash-env.sh' "$rc" || \
    echo 'export BASH_ENV="$HOME/.config/casu-shell/bash-env.sh"' >> "$rc"
done
echo "reinstall: BASH_ENV hook at $bash_env_dir/bash-env.sh (runtime must export BASH_ENV for exec-tool shells)"

# --- ~/.casu-shellrc: alias bash=cash (phase 4) ---
# created only if absent, never overwritten if present (rollback:
# remove the alias line; the alias builtin stays). expand_aliases
# first so the alias also expands in login -c, not only interactive.
if [ -d /home/hatch ]; then rc_home=/home/hatch; else rc_home=${HOME:-/home/hatch}; fi
rc_file=${CASU_SHELL_RC:-$rc_home/.casu-shellrc}
if [ -e "$rc_file" ]; then
  echo "reinstall: $rc_file exists, left untouched"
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

# --- verify ---
if [ "$no_chsh" = "1" ]; then
  CASU_SHELL_BIN=$bin "$bin" -c 'echo casu-shell-ok'
else
  CASU_SHELL_BIN=$bin CASU_SHELL_USER=$target_user "$script_dir/doctor.sh"
fi
echo "reinstall: done. rollback: $script_dir/rollback.sh"
