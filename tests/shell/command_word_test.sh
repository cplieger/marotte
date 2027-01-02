#!/usr/bin/env bash
# The first word of the compose file's `command:`: `store`, `admin` and `version` are handed on whole, and any
# other starts marotte with one warning that does not repeat it. Lint:
#   SC2015 - `[ cond ] && ok || no` cannot mis-fire: lib.sh's ok/no always return 0.
#   SC2016 - the patterns match literal "$VAR" text.
# shellcheck disable=SC2015,SC2016
set -u

# shellcheck source-path=SCRIPTDIR
. "$(dirname -- "$0")/lib.sh"
new_workdir >/dev/null

range=$(extract_range '^case "${1:-}" in$' '^esac$') || exit 1
printf '#!/bin/sh\nprintf "handed on:"\nprintf " %%s" "$@"\n' >"$WORK/marotte"
chmod +x "$WORK/marotte"
{
  printf 'set -euf\n'
  sed "s|/app/marotte|$WORK/marotte|" "$range"
  printf 'echo starts\n'
} >"$WORK/word.sh"

# word <argv...>: what the script does with these words of `command:`, its log in err.log.
word() { bash "$WORK/word.sh" "$@" 2>"$WORK/err.log"; }

[ "$(word)" = starts ] && [ ! -s "$WORK/err.log" ] \
  && ok "without a word marotte starts and nothing is logged" \
  || no "no word" "$(cat "$WORK/err.log")"

for argv in "store backup" "admin new-key" version; do
  # shellcheck disable=SC2086 # the words of one case
  got=$(word $argv)
  [ "$got" = "handed on: $argv" ] && [ ! -s "$WORK/err.log" ] \
    && ok "$argv is handed on whole" \
    || no "$argv" "$got $(cat "$WORK/err.log")"
done

got=$(word made-up-secret backup)
[ "$got" = starts ] && [ "$(wc -l <"$WORK/err.log")" -eq 1 ] && grep -q '^level=warn .*commands="store admin version"' "$WORK/err.log" \
  && ! grep -q 'made-up-secret' "$WORK/err.log" \
  && ok "an unknown word starts marotte, with one warning that does not repeat it" \
  || no "unknown word" "$got: $(cat "$WORK/err.log")"

report
