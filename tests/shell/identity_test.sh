#!/usr/bin/env bash
# ensure_identity(): a non-root uid whose passwd row is missing or names another home is mapped to
# $HOME through nss_wrapper files under $HOME/.cache/marotte/nss; root and a uid already at $HOME are
# left alone, and a mapping that does not take is undone with a warning. Lint:
#   SC2015 - `[ cond ] && ok || no` cannot mis-fire: lib.sh's ok/no always return 0.
#   SC2329 - the id and getent stubs are called only by the runtime-sourced function.
# shellcheck disable=SC2015,SC2329
set -u

# shellcheck source-path=SCRIPTDIR
. "$(dirname -- "$0")/lib.sh"
new_workdir >/dev/null

ENTRYPOINT=$REPO_ROOT/identity.sh
load_function ensure_identity
load_function _identity_off
load_function _passwd_home

WRAPPER=/opt/marotte/libnss_wrapper.so
# An operator preload every command can load: libc itself.
OPERATOR_LIB=$(find /lib /usr/lib -name libc.so.6 -print -quit 2>/dev/null)
[ -n "$OPERATOR_LIB" ] || {
  printf 'harness error: no libc.so.6 to stand in for an operator preload\n' >&2
  exit 1
}
OFF_MSG="ssh cannot see this uid's home; SSH hosts stay off"
ROOT_MSG="root's home is fixed at /config/home; SSH hosts stay off"

id() {
  case $1 in
    -u) printf '%s\n' "$STUB_UID" ;;
    -g) printf '%s\n' "$STUB_GID" ;;
    *) printf 'harness error: id %s\n' "$*" >&2 && exit 1 ;;
  esac
}

# getent passwd <uid|name>, reading the wrapper's file only when the wrapper is preloaded, as the
# real libnss_wrapper does. STUB_IGNORE_WRAPPER plays a library that failed to load.
getent() {
  local db=/dev/null
  [ "$1" = passwd ] && [ $# -eq 2 ] || {
    printf 'harness error: getent %s\n' "$*" >&2
    exit 1
  }
  db=$ETC/passwd
  if [ -z "${STUB_IGNORE_WRAPPER:-}" ] && [ -n "${NSS_WRAPPER_PASSWD:-}" ] \
    && [[ " ${LD_PRELOAD:-} " == *" $WRAPPER "* ]]; then
    db=$NSS_WRAPPER_PASSWD
  fi
  # The stub's own awk must not load the absent wrapper the subject exported.
  LD_PRELOAD='' awk -F: -v k="$2" '$1 == k || $3 == k {print; f = 1; exit} END {exit !f}' "$db"
}

# run_case <uid> <gid> <home> <passwd lines> <group lines>: runs ensure_identity in a subshell and
# records its exports, stderr and the files it left.
run_case() {
  CASE=$WORK/case$((++n))
  ETC=$CASE/etc
  mkdir -p "$ETC" "$CASE/home" || exit 1
  printf '%s' "$4" >"$ETC/passwd" && printf '%s' "$5" >"$ETC/group" || exit 1
  (
    STUB_UID=$1 STUB_GID=$2 HOME=$3
    ensure_identity "$ETC" 2>"$CASE/err"
    printf '%s\n' "${NSS_WRAPPER_PASSWD-unset}" "${NSS_WRAPPER_GROUP-unset}" "${LD_PRELOAD-unset}" >"$CASE/env"
  )
  mapfile -t ENV <"$CASE/env"
}
n=0

BASE_PASSWD=$'root:x:0:0:root:/config/home:/bin/bash\nnobody:x:65534:65534::/nonexistent:/usr/sbin/nologin\n'
BASE_GROUP=$'root:x:0:\nnogroup:x:65534:\n'

unset LD_PRELOAD NSS_WRAPPER_PASSWD NSS_WRAPPER_GROUP

H=$WORK/case1/home
run_case 1000 1000 "$H" "$BASE_PASSWD" "$BASE_GROUP"
NSS=$H/.cache/marotte/nss
[ "${ENV[0]}" = "$NSS/passwd" ] && [ "${ENV[1]}" = "$NSS/group" ] && [ "${ENV[2]}" = "$WRAPPER" ] \
  && ok "a uid with no row exports the wrapper and its two files" || no "no-row exports" "${ENV[*]}"
[ "$(grep -c ':1000:' "$NSS/passwd")" = 1 ] && grep -qx "marotte:x:1000:1000::$H:/bin/bash" "$NSS/passwd" \
  && grep -qx 'root:x:0:0:root:/config/home:/bin/bash' "$NSS/passwd" \
  && ok "a uid with no row is added as marotte with home \$HOME, the other rows kept" || no "no-row passwd" "$(cat "$NSS/passwd")"
grep -qx 'marotte:x:1000:' "$NSS/group" && grep -qx 'nogroup:x:65534:' "$NSS/group" \
  && ok "a gid with no group gets one, the other groups kept" || no "no-row group" "$(cat "$NSS/group")"
[ "$(stat -c %a "$NSS")" = 700 ] && [ "$(stat -c %a "$NSS/passwd")" = 644 ] && [ "$(stat -c %a "$NSS/group")" = 644 ] \
  && [ -z "$(find "$NSS" -name '*.tmp')" ] && [ ! -s "$WORK/case1/err" ] \
  && ok "the mapping folder is 0700, its files 0644, no temp left and nothing logged" || no "modes" "$(stat -c '%n %a' "$NSS" "$NSS"/*) err=$(cat "$WORK/case1/err")"

H=$WORK/case2/home
run_case 1000 1000 "$H" "${BASE_PASSWD}alice:x:1000:1000::/home/alice:/bin/sh"$'\n' "${BASE_GROUP}alice:x:1000:"$'\n'
NSS=$H/.cache/marotte/nss
[ "$(grep -c ':1000:' "$NSS/passwd")" = 1 ] && grep -qx "alice:x:1000:1000::$H:/bin/bash" "$NSS/passwd" \
  && [ "$(grep -c ':1000:' "$NSS/group")" = 1 ] \
  && ok "a row with another home is replaced, its name kept, its group not duplicated" || no "other-home row" "$(cat "$NSS/passwd")"

H=$WORK/case3/home
run_case 4242 4242 "$H" "${BASE_PASSWD}marotte:x:1000:1000::/config/home:/bin/bash"$'\n' "$BASE_GROUP"
NSS=$H/.cache/marotte/nss
grep -qx "marotte-4242:x:4242:4242::$H:/bin/bash" "$NSS/passwd" && grep -qx 'marotte:x:1000:1000::/config/home:/bin/bash' "$NSS/passwd" \
  && ok "a uid with no row, the name marotte taken, is added as marotte-<uid>" || no "taken name" "$(cat "$NSS/passwd")"

H=$WORK/case4/data-home
run_case 1000 1000 "$H" "${BASE_PASSWD}marotte:x:1000:1000:marotte:/config/home:/bin/bash"$'\n' "$BASE_GROUP"
grep -qx "marotte:x:1000:1000::$H:/bin/bash" "$H/.cache/marotte/nss/passwd" && [ "${ENV[2]}" = "$WRAPPER" ] \
  && ok "uid 1000 with a relocated HOME is mapped to it" || no "relocated 1000" "${ENV[*]}"

H=$WORK/case5/home
run_case 1000 1000 "$H" "${BASE_PASSWD}marotte:x:1000:1000:marotte:$H:/bin/bash"$'\n' "$BASE_GROUP"
[ "${ENV[*]}" = "unset unset unset" ] && [ ! -e "$H/.cache" ] && [ ! -s "$WORK/case5/err" ] \
  && ok "a uid whose row already names \$HOME is left alone" || no "already mapped" "${ENV[*]}"

H=$WORK/case6/home
run_case 0 0 "$H" "$BASE_PASSWD" "$BASE_GROUP"
[ "${ENV[*]}" = "unset unset unset" ] && [ ! -e "$H/.cache" ] && grep -qF "msg=\"$ROOT_MSG\"" "$WORK/case6/err" \
  && ok "root with a relocated HOME is not mapped and warns" || no "root relocated" "${ENV[*]} $(cat "$WORK/case6/err")"

run_case 0 0 /config/home "$BASE_PASSWD" "$BASE_GROUP"
[ "${ENV[*]}" = "unset unset unset" ] && [ ! -s "$WORK/case7/err" ] \
  && ok "root at /config/home is silent" || no "root home" "$(cat "$WORK/case7/err")"

H=$WORK/case8/ho:me
run_case 1000 1000 "$H" "$BASE_PASSWD" "$BASE_GROUP"
[ "${ENV[*]}" = "unset unset unset" ] && [ ! -e "$H/.cache" ] && grep -qF "msg=\"$OFF_MSG\"" "$WORK/case8/err" \
  && ok "a HOME holding ':' warns and exports nothing" || no "colon home" "${ENV[*]}"

run_case 1000 1000 relative/home "$BASE_PASSWD" "$BASE_GROUP"
[ "${ENV[*]}" = "unset unset unset" ] && grep -qF "msg=\"$OFF_MSG\"" "$WORK/case9/err" \
  && ok "a relative HOME warns and exports nothing" || no "relative home" "${ENV[*]}"

H=$WORK/case10/home
LD_PRELOAD=$OPERATOR_LIB run_case 1000 1000 "$H" "$BASE_PASSWD" "$BASE_GROUP"
[ "${ENV[2]}" = "$WRAPPER $OPERATOR_LIB" ] \
  && ok "an operator LD_PRELOAD is kept after the wrapper" || no "operator preload" "${ENV[2]}"

H=$WORK/case11/home
STUB_IGNORE_WRAPPER=1 LD_PRELOAD=$OPERATOR_LIB run_case 1000 1000 "$H" "$BASE_PASSWD" "$BASE_GROUP"
[ "${ENV[0]}" = unset ] && [ "${ENV[1]}" = unset ] && [ "${ENV[2]}" = "$OPERATOR_LIB" ] \
  && grep -qF "msg=\"$OFF_MSG\"" "$WORK/case11/err" \
  && ok "a mapping the lookup does not see is undone, the operator LD_PRELOAD restored, with a warning" \
  || no "mapping not taken" "${ENV[*]}"

report
