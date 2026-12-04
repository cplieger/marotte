#!/usr/bin/env bash
# migrate_legacy_kiro_home(): the one-time move of /config/kiro's settings into KIRO_HOME. It must never remove the
# source when the copy lands inside it or when a copy failed. Lint:
#   SC2015 - `[ cond ] && ok || no` cannot mis-fire: lib.sh's ok/no always return 0.
#   SC2329 - the cp stub is called only by the runtime-sourced function.
# shellcheck disable=SC2015,SC2329
set -u

# shellcheck source-path=SCRIPTDIR
. "$(dirname -- "$0")/lib.sh"
new_workdir >/dev/null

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

seed "$SRC"
migrate_legacy_kiro_home "$SRC" "$SRC" >"$WORK/out.log" 2>"$WORK/err.log"
[ -f "$SRC/settings/cli.json" ] && [ ! -s "$WORK/err.log" ] && [ ! -s "$WORK/out.log" ] \
  && ok "KIRO_HOME at the legacy folder is no migration" \
  || no "same folder" "$(cat "$WORK/err.log")"

report
