#!/usr/bin/env bash
# Installs tg, the Telegram CLI and TUI: https://github.com/RealDoc06/tg-cli
#
#   curl -fsSL https://tgc.li/install.sh | bash
#
# Works on Linux, macOS and Windows (Git Bash, MSYS2 or WSL). The binary goes
# to ~/.local/bin, or to $TG_INSTALL_DIR, and runs as tg or tg-cli. When
# ~/.local/bin is not on the PATH, tg is linked from a directory that is, or
# else the shell's startup file adds it. tg keeps itself up to date after.
set -euo pipefail

# Everything runs from main so a download cut short cannot run half a script.
main() {
  local repo=RealDoc06/tg-cli os arch ext="" dir tmp asset want got

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    MINGW* | MSYS* | CYGWIN*) os=windows ext=.exe ;;
    *) fail "unsupported system: $(uname -s)" ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "unsupported architecture: $(uname -m)" ;;
  esac
  # A shell running under Rosetta reports x86_64 on Apple silicon.
  if [ "$os" = darwin ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
    arch=arm64
  fi

  dir=${TG_INSTALL_DIR:-$HOME/.local/bin}
  asset=tg_${os}_${arch}${ext}
  tmp=$(mktemp -d)
  trap "rm -rf '$tmp'" EXIT # expanded now: tmp is gone by the time the trap runs

  echo "Downloading $asset"
  curl -fsSL "https://github.com/$repo/releases/latest/download/$asset" -o "$tmp/$asset" ||
    fail "download failed, see https://github.com/$repo/releases"
  curl -fsSL "https://github.com/$repo/releases/latest/download/checksums.txt" -o "$tmp/checksums.txt" ||
    fail "could not download the checksums"

  want=$(awk -v f="$asset" '$2 == f { print $1 }' "$tmp/checksums.txt")
  if command -v sha256sum >/dev/null; then
    got=$(sha256sum "$tmp/$asset" | cut -d' ' -f1)
  else
    got=$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1)
  fi
  [ -n "$want" ] && [ "$want" = "$got" ] || fail "checksum mismatch for $asset"

  mkdir -p "$dir"
  dir=$(CDPATH= cd "$dir" && pwd) # links need the full path
  chmod +x "$tmp/$asset"
  mv -f "$tmp/$asset" "$dir/tg$ext"
  echo "Installed $("$dir/tg$ext" --version) to $dir/tg$ext"

  if [ "$os" = windows ]; then # links are copies there, and would miss updates
    if [ ! -e "$dir/tg-cli" ]; then
      printf '#!/bin/sh\nexec "${0%%/*}/tg.exe" "$@"\n' >"$dir/tg-cli"
      chmod +x "$dir/tg-cli"
    fi
  else
    link "$dir/tg" "$dir/tg-cli" || true
  fi

  if ! on_path "$dir"; then
    if [ -n "${TG_INSTALL_DIR:-}" ]; then
      echo "Add $dir to your PATH to run it as \`tg\`:  export PATH=\"$dir:\$PATH\""
    elif [ "$os" = windows ] || ! link_on_path "$dir/tg"; then
      add_to_path "$os"
      echo "Open a new terminal first: this one does not know \`tg\` yet."
    fi
  fi
  echo "Next: run \`tg login\`, then \`tg\`."
}

on_path() {
  case ":$PATH:" in *":$1:"*) ;; *) return 1 ;; esac
}

# Links $2 to $1, unless something else is already there.
link() {
  if [ -e "$2" ] || [ -L "$2" ]; then
    [ "$(readlink "$2")" = "$1" ] || return 1
  fi
  ln -sf "$1" "$2"
}

# Links tg from a directory that every open terminal already looks in.
link_on_path() {
  local place
  for place in "$HOME/bin" /opt/homebrew/bin /usr/local/bin; do
    if on_path "$place" && [ -w "$place" ] && link "$1" "$place/tg" &&
      [ "$(command -v tg)" = "$place/tg" ]; then # not hidden by another tg
      link "$1" "$place/tg-cli" || true
      echo "Linked it from $place"
      return
    fi
  done
  return 1
}

# Adds ~/.local/bin to the PATH in the startup file of the user's shell.
add_to_path() {
  local file line='export PATH="$HOME/.local/bin:$PATH"' name
  case ${SHELL:-} in
    */zsh) file=${ZDOTDIR:-$HOME}/.zshrc ;;
    */fish) file=${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/tg.fish line='fish_add_path "$HOME/.local/bin"' ;;
    */bash)
      file=$HOME/.bashrc
      if [ "$1" = darwin ]; then file=$HOME/.bash_profile; fi
      if [ "$1" != linux ]; then # terminals open login shells, which read the first of these
        for name in .bash_profile .bash_login .profile; do
          if [ -f "$HOME/$name" ]; then file=$HOME/$name && break; fi
        done
      fi
      ;;
    *) file=$HOME/.profile ;;
  esac
  if ! grep -qsFx "$line" "$file"; then
    mkdir -p "$(dirname "$file")"
    printf '\n%s\n' "$line" >>"$file"
    echo "Added ~/.local/bin to your PATH in $file"
  fi
}

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

main "$@"
