#!/usr/bin/env bash
# build.sh — gavel launcher.
# Requires Bash 5.0 or later. gavel build runs the build, prep and the release.
if [ "${BASH_VERSINFO[0]}" -lt 5 ]; then
  printf 'build.sh: needs Bash 5.0 or later; this is Bash %s (%s). Install a newer Bash, such as with brew install bash, put it first on PATH, and rerun ./build.sh.\n' "$BASH_VERSION" "$BASH" >&2
  exit 1
fi
set -euo pipefail

# ── build ────────────────────────────────────────────────────────────────────

# --- build launcher ---
# gavel build finds the stack from the manifests and runs the build. _build_pin
# names the gavel version that builds this repository; it moves only in a
# release that changes what gavel build does.
_build_pin=v0.83.0
_build_module=github.com/queone/gavel

# _launch_private reports whether path $1 is a real entry that this user
# owns and no one else can write. A folder with an access control list is
# refused: ls marks it with +, and on macOS ls -le lists its entries.
_launch_private() { # $1=folder
  local mode
  [ ! -L "$1" ] && [ -O "$1" ] || return 1
  if [[ $OSTYPE == darwin* ]]; then
    mode=$(LC_ALL=C ls -lde -- "$1") || return 1
  else
    mode=$(LC_ALL=C ls -ld -- "$1") || return 1
  fi
  [[ $mode != *$'\n'* && ${mode:5:1} != w && ${mode:8:1} != w && ${mode:10:1} != + ]]
}

# _launch_writable reports whether this user can write in folder $1, creating
# it closed to others when absent. The Codex sandbox can deny a write that the
# permission bits allow, so it writes a probe.
_launch_writable() { # $1=folder
  local probe=''
  case "$1" in /*) ;; *) return 1 ;; esac
  if (umask 077 && mkdir -p -- "$1") 2>/dev/null && probe=$(mktemp -d "$1/.gavel-probe.XXXXXX" 2>/dev/null) &&
    { : >"$probe/probe"; } 2>/dev/null && rm -rf -- "$probe" 2>/dev/null; then
    return 0
  fi
  [ -z "$probe" ] || rm -rf -- "$probe" 2>/dev/null || :
  return 1
}

# _launch_folder makes folder $1 for the launcher's own files, and refuses it
# unless only this user can write it.
_launch_folder() { # $1=folder
  if (umask 077 && mkdir -p -- "$1") && [ -d "$1" ] && _launch_private "$1" && _launch_writable "$1"; then
    return 0
  fi
  printf 'build.sh: %s must be a folder that only you can write; remove it and rerun ./build.sh\n' "$1" >&2
  return 1
}

# _launch_gocache points GOCACHE into the private temporary folder $1 inside
# the Codex sandbox, where the default cache can be read-only.
_launch_gocache() { # $1=private temporary folder
  local cache
  [ "${CODEX_SANDBOX:-}" = seatbelt ] || return 0
  cache=${GOCACHE:-}
  if [ -z "$cache" ]; then
    cache=$(GOTOOLCHAIN=local go env GOCACHE 2>/dev/null) || cache=''
  fi
  ! _launch_writable "$cache" || return 0
  _launch_folder "$1" || return 1
  GOCACHE="$1/go-cache"
  _launch_folder "$GOCACHE" || return 1
  export GOCACHE
}

# _launch_install installs the pinned gavel into the validated cache folder $1. It
# installs into a private stage first, then moves the finished binary into
# place, so two builds started at once cannot break each other.
_launch_install() { # $1=cache folder $2=binary name
  local stage
  if ! stage=$(mktemp -d "$1/.install.XXXXXX"); then
    printf 'build.sh: cannot write %s\n' "$1" >&2
    return 1
  fi
  trap 'rm -rf -- "$stage"; exit 129' HUP
  trap 'rm -rf -- "$stage"; exit 130' INT
  trap 'rm -rf -- "$stage"; exit 143' TERM
  if ! GOBIN="$stage" go install "$_build_module/cmd/gavel@$_build_pin" ||
    [ ! -f "$stage/$2" ] || [ -L "$stage/$2" ] || ! chmod 700 "$stage/$2" ||
    ! _launch_private "$stage/$2" || ! mv -f -- "$stage/$2" "$1/$2"; then
    rm -rf -- "$stage"
    trap - HUP INT TERM
    printf 'build.sh: cannot install gavel %s; a first install needs its Go modules and a usable Go toolchain\n' "$_build_pin" >&2
    return 1
  fi
  rm -rf -- "$stage"
  trap - HUP INT TERM
}

# build_launch runs gavel build. In gavel itself it builds ./cmd/gavel into a
# private folder for this run, which that binary removes as it starts.
# Elsewhere it runs the pinned release from a cache that only this user can
# write, keyed by pin, OS and architecture, and installs it there once. Start-up
# works offline once the pinned binary is cached.
build_launch() {
  local name=gavel cache key private self dir binary install_dir=''
  case "$(uname -s)" in MINGW* | MSYS* | CYGWIN*) name=gavel.exe ;; esac
  private="$(_tmp_root)/gavel-launch-$(id -u)"
  if [ -f cmd/gavel/main.go ] && [ "$(_go_module .)" = "$_build_module" ]; then
    _launch_gocache "$private" || return 1
    self=$(mktemp -d "$(_tmp_root)/gavel-self.XXXXXX") || return 1
    trap 'rm -rf -- "$self"; exit 129' HUP
    trap 'rm -rf -- "$self"; exit 130' INT
    trap 'rm -rf -- "$self"; exit 143' TERM
    if ! go build -o "$self/$name" ./cmd/gavel; then
      rm -rf -- "$self"
      return 1
    fi
    trap - HUP INT TERM
    # The binary removes the folder this names as it starts. When it cannot
    # start, as from a temporary folder that forbids running programs, the
    # shell goes on here and removes it. Bash exits on a failed exec under
    # set -e even with execfail, so errexit goes first.
    export GAVEL_LAUNCH_COPY="$self"
    shopt -s execfail
    set +e
    exec "$self/$name" build worktree "$@"
    rm -rf -- "$self"
    return 126
  fi
  key="$_build_pin/$(uname -s)-$(uname -m)"
  for cache in "${XDG_CACHE_HOME:-${HOME:-}/.cache}/gavel" "$private"; do
    [[ $cache == /* ]] || continue
    # A later cache can already hold the pin even when the first became
    # writable again. Only inspect it on that path if it has an executable.
    if [ -n "$install_dir" ] && [ ! -x "$cache/$key/$name" ]; then
      continue
    fi
    for dir in "$cache" "$cache/$_build_pin" "$cache/$key"; do
      if [ ! -e "$dir" ] && [ ! -L "$dir" ]; then
        (umask 077 && mkdir -p -- "$dir") 2>/dev/null || continue 2
      fi
      if [ ! -d "$dir" ] || ! _launch_private "$dir"; then
        printf 'build.sh: %s must be a folder that only you can write; remove it and rerun ./build.sh\n' "$dir" >&2
        return 1
      fi
    done
    binary="$cache/$key/$name"
    if [ -e "$binary" ] || [ -L "$binary" ]; then
      if [ ! -f "$binary" ] || ! _launch_private "$binary"; then
        printf 'build.sh: %s must be a regular file that only you can write\n' "$binary" >&2
        return 1
      fi
    fi
    if [ -x "$binary" ]; then
      # A warm full build needs the same Go cache as a cold one, with a tier
      # too. Help and Markdown can start without Go.
      case ${1:-} in '' | -v | --verbose | -c | --check=*) _launch_gocache "$private" || return 1 ;; esac
      exec "$binary" build "$_build_pin" "$@"
    fi
    if [ -z "$install_dir" ] && _launch_writable "$cache/$key"; then
      install_dir="$cache/$key"
    fi
  done
  if [ -z "$install_dir" ]; then
    printf 'build.sh: cannot write the launcher cache or its fallback %s\n' "$private" >&2
    return 1
  fi
  _launch_gocache "$private" || return 1
  _launch_install "$install_dir" "$name" || return 1
  exec "$install_dir/$name" build "$_build_pin" "$@"
}
# --- end build launcher ---

_go_module() { # $1=root [$2=strip]
  local path
  path=$(awk '$1 == "module" { print $2; exit }' "$1/go.mod" 2>/dev/null)
  [ -z "${2:-}" ] || case "$path" in */v[1-9] | */v[1-9][0-9] | */v[1-9][0-9][0-9]) path=${path%/*} ;; esac
  printf '%s' "$path"
}

_tmp_root() { # print ${TMPDIR:-/tmp} without trailing slashes; empty when TMPDIR=/
  local root="${TMPDIR:-/tmp}"
  while [ "${root%/}" != "$root" ]; do
    root="${root%/}"
  done
  printf '%s\n' "$root"
}

# main sends every command, prep and the release included, to gavel build.
main() {
  build_launch "$@"
}

if [ "${BASH_SOURCE[0]}" = "${0}" ]; then
  main "$@"
fi
