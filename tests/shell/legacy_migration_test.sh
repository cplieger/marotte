#!/usr/bin/env bash
# migrate_legacy_kiro_home(): the one-time move of /config/kiro's settings into KIRO_HOME. It must never remove the
# source when the copy lands inside it or when a copy failed. Lint:
#   SC2015 - `[ cond ] && ok || no` cannot mis-fire: lib.sh's ok/no always return 0.
#   SC2016 - the extract_range pattern matches literal "$HOME" text.
#   SC2329 - the cp and rm stubs are called only by the runtime-sourced code.
# shellcheck disable=SC2015,SC2016,SC2329
set -u

# shellcheck source-path=SCRIPTDIR
. "$(dirname -- "$0")/lib.sh"
new_workdir >/dev/null

load_function outside_tree
load_function publish_file
load_function publish_tree
load_function migrate_legacy_kiro_home

seed() {
  rm -rf "$1"
  mkdir -p "$1/settings" "$1/steering" "$1/agents" || exit 1
  printf '{"canary":1}\n' >"$1/settings/cli.json"
  printf 'custom\n' >"$1/steering/custom.md"
  printf 'agent\n' >"$1/agents/a.json"
}

SRC="$WORK/legacy"

seed "$SRC"
DEST="$WORK/home/.kiro"
migrate_legacy_kiro_home "$SRC" "$DEST" >"$WORK/out.log" 2>"$WORK/err.log"
[ ! -e "$SRC" ] && grep -Fq canary "$DEST/settings/cli.json" && [ -f "$DEST/agents/a.json" ] \
  && ok "a separate destination receives the state and the source is removed" \
  || no "separate destination" "$(cat "$WORK/err.log")"

seed "$SRC"
migrate_legacy_kiro_home "$SRC" "$SRC/new" >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/settings/cli.json" ] && grep -Fq 'KIRO_HOME lies inside the legacy kiro state folder' "$WORK/err.log" \
  && ! grep -Fq "$SRC" "$WORK/err.log" \
  && ok "a destination inside the source is refused and the source survives" \
  || no "nested destination" "source gone or no refusal: $(cat "$WORK/err.log")"

seed "$SRC"
migrate_legacy_kiro_home "$SRC" "$WORK" >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/settings/cli.json" ] && grep -Fq 'the legacy kiro state folder lies inside KIRO_HOME' "$WORK/err.log" \
  && ok "a source inside the destination is refused and the source survives" \
  || no "source inside destination" "$(cat "$WORK/err.log")"

seed "$SRC"
(
  cp() { return 1; }
  migrate_legacy_kiro_home "$SRC" "$WORK/other/.kiro"
) >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/settings/cli.json" ] && grep -Fq 'could not be copied to KIRO_HOME; it was kept' "$WORK/err.log" \
  && ok "a failed copy keeps the source for the next boot" \
  || no "failed copy" "source gone or no warning: $(cat "$WORK/err.log")"

# A destination folder linked into the legacy tree would receive the copy the source removal then deletes.
seed "$SRC"
mkdir -p "$SRC/staging" "$WORK/linked/.kiro" && ln -s "$SRC/staging" "$WORK/linked/.kiro/settings"
migrate_legacy_kiro_home "$SRC" "$WORK/linked/.kiro" >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/settings/cli.json" ] && grep -Fq 'a KIRO_HOME folder links into the legacy kiro state folder' "$WORK/err.log" \
  && ! grep -Fq "$WORK" "$WORK/err.log" \
  && ok "a destination folder linked into the source is refused and the source survives" \
  || no "linked destination folder" "source gone or no refusal: $(cat "$WORK/err.log")"

seed "$SRC"
mkdir -p "$SRC/agents/sub" "$SRC/keep" "$WORK/linkedsub/.kiro/agents" && printf 'nested\n' >"$SRC/agents/sub/n.json"
ln -s "$SRC/keep" "$WORK/linkedsub/.kiro/agents/sub"
migrate_legacy_kiro_home "$SRC" "$WORK/linkedsub/.kiro" >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/agents/sub/n.json" ] && grep -Fq 'a KIRO_HOME folder links into the legacy kiro state folder' "$WORK/err.log" \
  && ! grep -Fq "$WORK" "$WORK/err.log" \
  && ok "an agents subfolder linked into the source is refused and the source survives" \
  || no "linked agents subfolder" "source gone or no refusal: $(cat "$WORK/err.log")"

# A boot killed mid-copy must leave no partial file a later boot mistakes for an agent already there.
seed "$SRC"
(
  cp() {
    command cp "$@" || return 1
    local target=${!#}
    [ -d "$target" ] || return 0
    find "$target" -type f -exec sh -c 'printf partial >"$1"' _ {} \;
    return 137
  }
  migrate_legacy_kiro_home "$SRC" "$WORK/retry/.kiro"
) >"$WORK/out.log" 2>"$WORK/err.log"
migrate_legacy_kiro_home "$SRC" "$WORK/retry/.kiro" >>"$WORK/out.log" 2>>"$WORK/err.log"
[ ! -e "$SRC" ] && grep -Fxq agent "$WORK/retry/.kiro/agents/a.json" && grep -Fq canary "$WORK/retry/.kiro/settings/cli.json" \
  && ! find "$WORK/retry/.kiro" -name '*migrating*' | grep -q . \
  && ok "an interrupted copy is redone whole on the next boot" \
  || no "interrupted copy" "a.json=$(cat "$WORK/retry/.kiro/agents/a.json" 2>&1) $(cat "$WORK/err.log")"

seed "$SRC"
migrate_legacy_kiro_home "$SRC" "$SRC" >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/settings/cli.json" ] && [ ! -s "$WORK/err.log" ] && [ ! -s "$WORK/out.log" ] \
  && ok "KIRO_HOME at the legacy folder is no migration" \
  || no "same folder" "$(cat "$WORK/err.log")"

# rm's own stderr names the path it could not remove, so a failed removal prints a fixed warning only.
seed "$SRC"
(
  rm() {
    [ "${!#}" = "$SRC" ] || {
      command rm "$@"
      return
    }
    printf 'rm: cannot remove %s: Permission denied\n' "$*" >&2
    return 1
  }
  migrate_legacy_kiro_home "$SRC" "$WORK/review-dest/.kiro"
) >"$WORK/out.log" 2>"$WORK/err.log"
! grep -Fq "$WORK" "$WORK/err.log" && grep -Fq 'the legacy kiro state was copied to KIRO_HOME but could not be removed' "$WORK/err.log" \
  && ok "a failed removal warns without a path" \
  || no "failed removal" "$(cat "$WORK/err.log")"

RESIDUE=$(extract_range '^if ! rm -rf "\$HOME\/\.local\/bin"\/kiro-cli\* 2>\/dev\/null; then$' '^fi$' "$WORK/residue.sh") || exit 1
(
  HOME="$WORK/review-home"
  rm() {
    printf 'rm: cannot remove %s: Permission denied\n' "$*" >&2
    return 1
  }
  # shellcheck disable=SC1090
  . "$RESIDUE"
) >"$WORK/out.log" 2>"$WORK/err.log"
! grep -Fq "$WORK" "$WORK/err.log" && grep -Fq 'failed to remove legacy kiro-cli residue from HOME/.local/bin' "$WORK/err.log" \
  && ok "a failed residue removal warns without a path" \
  || no "failed residue removal" "$(cat "$WORK/err.log")"

report
