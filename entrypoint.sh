#!/bin/bash

# Make an untrusted value safe in a logfmt line: it cannot split the line nor close a quoted field.
# Truncate to $2 (default 200) before doubling backslashes, or the doubling could split a `\\` pair.
logfmt_value() {
  local raw=$1 safe
  safe=${raw:0:${2:-200}}
  safe=${safe//\\/\\\\}
  safe=${safe//[![:print:]]/?}
  safe=${safe//\"/\'}
  printf '%s' "$safe"
}

# A process that recreates /tmp under umask 022 leaves it 0755; a symlinked /tmp is the operator's.
# 01777, not 1777: GNU chmod keeps a directory's setgid bit below five digits (coreutils manual, Directory Setuid and Setgid).
restore_tmp_mode() {
  local dir=$1 was now msg="the temp folder had the wrong mode; restored it to 1777"
  [ -L "$dir" ] && return 0
  was=$(stat -c %a "$dir" 2>/dev/null) || was=missing
  [ -d "$dir" ] && [ "$was" = 1777 ] && return 0
  [ "$was" = missing ] && msg="the temp folder was missing; created it at mode 1777"
  mkdir -p "$dir" 2>/dev/null && chmod 01777 "$dir" 2>/dev/null
  now=$(stat -c %a "$dir" 2>/dev/null) || now=missing
  if [ -d "$dir" ] && [ "$now" = 1777 ]; then
    printf 'level=warn msg="%s" path="%s" was=%s component=entrypoint\n' "$msg" "$(logfmt_value "$dir")" "$was" >&2
  else
    printf 'level=warn msg="could not restore the temp folder to mode 1777; a process running as another uid may fail to write temporary files" path="%s" was=%s now=%s component=entrypoint\n' \
      "$(logfmt_value "$dir")" "$was" "$now" >&2
  fi
  return 0
}

restore_tmp_mode /tmp

# Sets CONFIG_DIR, TOOLS, KIRO_HOME, PATH, GOPATH and GOBIN from `$1 paths`, the server's own
# derivation (internal/composition/paths.go), so this script acts on the folders the server uses.
# TOOLS is empty when the server rejects the tools folder, which this script then leaves alone.
# MAROTTE_LOGIN_PATH carries that PATH past Debian's /etc/profile to every login shell the server
# starts (login-path.sh, the image's profile.d drop-in).
load_boot_paths() {
  local out
  out=$("$1" paths) || return 1
  eval "$out" || return 1
  export MAROTTE_LOGIN_PATH=$PATH
}

# `paths` refuses only a config folder the server would refuse too, and has printed why.
if ! load_boot_paths /app/marotte; then
  sleep 10
  exit 1
fi

# kiro-cli pins, tracked by Renovate against
# https://desktop-release.q.us-east-1.amazonaws.com/index.json. The server installs
# from them (internal/composition/kirocli.go) and enforces both per-arch sha256s.
# Keep them bare double-quoted literals under their `# renovate:` anchors: the
# shared custom datasource matches exactly this shape (tests/shell/pins_export_test.sh).
# renovate: datasource=custom.kiro-cli depName=kiro-cli
KIRO_CLI_VERSION="3.8.2"
KIRO_CLI_SHA256="dc3777edc1b4f6a8dfcaf3ad14bfc8ac5dea92d899a8561b8cf410954e7cc0ad"
# The `# kiro-cli <version>` trailer is Renovate's anchor for this digest.
# renovate: datasource=custom.kiro-cli-arm64 depName=kiro-cli-arm64
KIRO_CLI_SHA256_ARM64="a0d1bcba01e20490db307a170571504bbffe7ef54587c43f896dbba1d4269fa0" # kiro-cli 3.8.2

# Without the export the server sees no pins and turns its readiness gate off,
# reporting healthy while installing nothing.
export KIRO_CLI_VERSION KIRO_CLI_SHA256 KIRO_CLI_SHA256_ARM64

# bin/ is made here so PATH never races the engine, which makes its other subtrees, and
# kiro-cli-versions (the server's install root) so this failure branch covers it. That root
# must stay a sibling of opt/: the engine prunes every non-current directory under opt/<tool>.
# The config dir is made even when the tools dir lies elsewhere, or flock would create a file.
# ~/.ssh is born 700, the mode the server holds it at, so a fresh volume logs no change.
# shellcheck disable=SC2153 # load_boot_paths sets TOOLS and KIRO_HOME through eval
# mkdir's own stderr names the path, which is operator input, so it is dropped for a value-free line.
if ! mkdir -p "$CONFIG_DIR" ${TOOLS:+"$TOOLS/bin" "$TOOLS/kiro-cli-versions"} \
  "$HOME/.local/share/kiro-cli" \
  "$KIRO_HOME" "$HOME/.cache/go-build" "$HOME/.docker/cli-plugins" 2>/dev/null \
  || ! { [ -d "$HOME/.ssh" ] || mkdir -m 700 "$HOME/.ssh" 2>/dev/null; }; then
  printf "ERROR: failed to create required directories (is the KIRO_CONFIG_DIR folder mounted and writable?)\n"
  sleep 10
  exit 1
fi

# Returns 1, with marotte's own refusal line, when a running marotte holds one of the
# folders: this script's deletions below would otherwise run against its live tree
# before marotte's claim (internal/composition/instance_lock.go) refuses. It probes
# both locks that claim takes, the folder and its marotte.lock. The probe keeps no
# lock, and any failure other than contention leaves the refusal to marotte. Its
# arguments are pairs of a setting name and its folder; the line names the setting,
# never the folder, whose path is operator input.
refuse_held_roots() {
  local setting root rc pid
  while [ "$#" -ge 2 ]; do
    setting=$1 root=$2
    shift 2
    rc=0
    flock -n -E 75 "$root" true 2>/dev/null || rc=$?
    if [ "$rc" -ne 75 ] && [ -f "$root/marotte.lock" ]; then
      rc=0
      flock -n -E 75 "$root/marotte.lock" true 2>/dev/null || rc=$?
    fi
    [ "$rc" -eq 75 ] || continue
    pid=$(head -c 32 "$root/marotte.lock" 2>/dev/null | tr -dc '0-9')
    printf 'level=error msg="another marotte instance holds this folder, so this one is refusing to start" root=%s holder_pid=%s component=entrypoint\n' \
      "$setting" "${pid:-0}" >&2
    return 1
  done
  return 0
}

refuse_held_roots KIRO_CONFIG_DIR "$CONFIG_DIR" KIRO_HOME "$KIRO_HOME" ${TOOLS:+MAROTTE_TOOLS_DIR "$TOOLS"} || exit 1

# Succeeds when the existing folder $1 resolves to a tree sharing nothing with the resolved folder
# $2, in either direction.
outside_tree() {
  local r
  r=$(realpath -e -- "$1" 2>/dev/null) || return 1
  case "$r/" in "$2"/*) return 1 ;; esac
  case "$2/" in "$r"/*) return 1 ;; esac
  return 0
}

# Copies file $1 to $2 through a temporary name beside $2, so an interrupted copy never leaves
# a partial $2. The rename replaces a link at $2 instead of writing through it.
publish_file() {
  local tmp="$2.marotte-migrating"
  cp -L --remove-destination -- "$1" "$tmp" && mv -fT -- "$tmp" "$2"
}

# Moves each entry of the staged tree $1 to the same place under $2 unless $2 already has one;
# every folder it moves into must stay outside the resolved legacy folder $3 (exit 2 otherwise).
publish_tree() {
  local stage=$1 to=$2 rsrc=$3 rel
  while IFS= read -r -d '' rel; do
    rel=${rel#./}
    if [ -d "$stage/$rel" ] && [ ! -L "$stage/$rel" ]; then
      mkdir -p -- "$to/$rel" || return 1
      outside_tree "$to/$rel" "$rsrc" || return 2
    elif [ ! -e "$to/$rel" ] && [ ! -L "$to/$rel" ]; then
      mv -T -- "$stage/$rel" "$to/$rel" || return 1
    fi
  done < <(cd -- "$stage" && find . -mindepth 1 -print0)
}

# One-time migration from the legacy KIRO_HOME (/config/kiro) to the current one; only the
# settings, the custom steering doc and the agents carry over. A destination inside the source,
# the source inside the destination, or a destination folder linked into the source, is refused:
# the copy would land in the tree it then removes. Each file is published under its final name
# only once complete, and the source is removed only once every copy succeeded, so a failed or
# interrupted one is redone whole next boot.
migrate_legacy_kiro_home() {
  local src=$1 dest=$2 rsrc rdest stage rc=0
  [ -d "$src" ] || return 0
  rsrc=$(realpath -m -- "$src") && rdest=$(realpath -m -- "$dest") || return 0
  [ "$rsrc" = "$rdest" ] && return 0
  case "$rdest/" in "$rsrc"/*)
    printf 'level=warn msg="KIRO_HOME lies inside the legacy kiro state folder, so it was not migrated; point KIRO_HOME elsewhere" component=entrypoint\n' >&2
    return 0
    ;;
  esac
  case "$rsrc/" in "$rdest"/*)
    printf 'level=warn msg="the legacy kiro state folder lies inside KIRO_HOME, so it was not migrated" component=entrypoint\n' >&2
    return 0
    ;;
  esac
  printf 'level=info msg="migrating legacy kiro state to KIRO_HOME" component=entrypoint\n'
  stage="$dest/agents.marotte-migrating"
  {
    mkdir -p -- "$dest/settings" "$dest/steering" "$dest/agents" || rc=1
    if [ "$rc" -eq 0 ]; then
      outside_tree "$dest/settings" "$rsrc" && outside_tree "$dest/steering" "$rsrc" \
        && outside_tree "$dest/agents" "$rsrc" || rc=2
    fi
    # Legacy copies are newer than anything at the destination; agents already there are kept.
    if [ "$rc" -eq 0 ]; then
      { [ ! -f "$src/settings/cli.json" ] || publish_file "$src/settings/cli.json" "$dest/settings/cli.json"; } \
        && { [ ! -f "$src/steering/custom.md" ] || publish_file "$src/steering/custom.md" "$dest/steering/custom.md"; } || rc=1
    fi
    if [ "$rc" -eq 0 ] && [ -d "$src/agents" ]; then
      rm -rf -- "$stage" && mkdir -- "$stage" && cp -rL -- "$src/agents/." "$stage/" || rc=1
      [ "$rc" -ne 0 ] || publish_tree "$stage" "$dest/agents" "$rsrc" || rc=$?
      rm -rf -- "$stage" || rc=1
    fi
  } 2>/dev/null
  if [ "$rc" -eq 2 ]; then
    printf 'level=warn msg="a KIRO_HOME folder links into the legacy kiro state folder, so it was not migrated and the legacy state was kept" component=entrypoint\n' >&2
    return 0
  fi
  if [ "$rc" -ne 0 ]; then
    printf 'level=warn msg="the legacy kiro state could not be copied to KIRO_HOME; it was kept and the next boot tries again" component=entrypoint\n' >&2
    return 0
  fi
  # A stale environment.md would load before marotte regenerates it. rm's own stderr names the path.
  if ! { rm -f -- "$dest/steering/environment.md" && rm -rf -- "$src"; } 2>/dev/null; then
    printf 'level=warn msg="the legacy kiro state was copied to KIRO_HOME but could not be removed" component=entrypoint\n' >&2
  fi
}

migrate_legacy_kiro_home /config/kiro "$KIRO_HOME"
# Older images left kiro-cli dispatchers in $HOME/.local/bin, which is on PATH and
# on the volume, so a bare `kiro-cli` could resolve to an unpinned copy. It lives
# here because it is outside $TOOLS, the server's tree. An unmatched glob returns 0,
# so a failure is real.
if ! rm -rf "$HOME/.local/bin"/kiro-cli* 2>/dev/null; then
  printf "WARNING: failed to remove legacy kiro-cli residue from HOME/.local/bin; an unpinned copy may stay resolvable by bare name\n" >&2
fi

# Repair an interrupted dpkg transaction before the listener binds: apt installs are the tools
# engine's, and it cannot repair a database it does not own. Gate on the audit OUTPUT as well as
# its status, because `dpkg --audit` exits 0 while reporting unconfigured packages; a non-empty
# updates journal is a third trigger.
dpkg_audit_rc=0
dpkg_audit_out=$(timeout --signal=TERM --kill-after=30s 300s dpkg --audit 2>/dev/null) || dpkg_audit_rc=$?
# A truncated first line is enough to name the state.
dpkg_audit_summary=$(printf '%s' "${dpkg_audit_out:0:400}" | tr '\n' ' ')
if [ "$dpkg_audit_rc" -ne 0 ] || [ -n "$dpkg_audit_out" ] \
  || [ -n "$(ls -A /var/lib/dpkg/updates 2>/dev/null)" ]; then
  printf 'level=warn msg="dpkg is in an interrupted state (an install was killed mid-transaction); reconfiguring" audit_rc=%d audit="%s" component=entrypoint\n' \
    "$dpkg_audit_rc" "$(logfmt_value "$dpkg_audit_summary" 400)" >&2
  dpkg_fix_rc=0
  timeout --signal=TERM --kill-after=30s 300s dpkg --configure -a || dpkg_fix_rc=$?
  if [ "$dpkg_fix_rc" -ne 0 ]; then
    printf 'level=warn msg="dpkg --configure -a failed; apt installs will keep failing until the container is recreated" rc=%d component=entrypoint\n' "$dpkg_fix_rc" >&2
  fi
fi

# The server owns the rest of kiro-cli (download, verify, install, select, prune)
# and binds its listener first, so a first-boot download shows as /healthz
# unhealthy with a reason.
exec /app/marotte
