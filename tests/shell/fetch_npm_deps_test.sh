#!/usr/bin/env bash
# scripts/fetch-npm-deps.sh is the image build's only integrity gate on the npm tarballs, and a
# healthy build takes none of its refusals. It runs as a whole script under sh (dash in the Debian
# builder) against fixture lockfiles and a curl stub that serves fixture tarballs.
# Lint directives:
#   SC2015 - `[ cond ] && ok || no` cannot mis-fire: lib.sh's ok/no always return 0.
# shellcheck disable=SC2015
set -u

# shellcheck source-path=SCRIPTDIR
. "$(dirname -- "$0")/lib.sh"
new_workdir >/dev/null

# Overridable so a red-check can point the test at a mutated /tmp copy.
SCRIPT="${MAROTTE_FETCH_NPM_DEPS:-$REPO_ROOT/scripts/fetch-npm-deps.sh}"
[ -r "$SCRIPT" ] || {
  printf 'harness error: fetch-npm-deps.sh is not readable at %s\n' "$SCRIPT" >&2
  exit 1
}

REG=https://registry.npmjs.org
URL_TOP=$REG/@cplieger/top/-/top-1.0.0.tgz
URL_DEP=$REG/@cplieger/dep/-/dep-1.0.0.tgz
URL_DEV=$REG/devonly/-/devonly-1.0.0.tgz
URL_DEVOPT=$REG/devopt/-/devopt-1.0.0.tgz
mkdir -p "$WORK/bin" "$WORK/tmp" "$WORK/good" "$WORK/bad"
# pack <name> <content> <dir>: a tarball with npm's package/ prefix, named as its URL's basename.
pack() {
  mkdir -p "$WORK/src/$1/package"
  printf '%s\n' "$2" >"$WORK/src/$1/package/index.js"
  tar -czf "$3/$1-1.0.0.tgz" -C "$WORK/src/$1" package
  rm -rf "$WORK/src/$1"
}
pack top top "$WORK/good"
pack dep dep "$WORK/good"
pack devonly devonly "$WORK/good"
pack devopt devopt "$WORK/good"
cp "$WORK/good/dep-1.0.0.tgz" "$WORK/good/devonly-1.0.0.tgz" "$WORK/bad/"
pack top tampered "$WORK/bad"
sri() { openssl dgst -sha512 -binary "$WORK/good/$1-1.0.0.tgz" | base64 -w0; }
SRI_TOP=$(sri top)
SRI_DEP=$(sri dep)
SRI_DEV=$(sri devonly)
SRI_DEVOPT=$(sri devopt)
for s in "$SRI_TOP" "$SRI_DEP" "$SRI_DEV" "$SRI_DEVOPT"; do
  [ ${#s} -eq 88 ] || {
    printf 'harness error: could not compute a fixture sha512 (%s)\n' "$s" >&2
    exit 1
  }
done

# lock <top-integrity-line>: npm's lockfile v3 layout with a root entry, a production package
# with a nested transitive dependency, a dev-only package, and a devOptional one (a dev dependency
# that is also a production package's optional peer).
lock() {
  cat <<EOF
{
  "name": "fixture",
  "lockfileVersion": 3,
  "packages": {
    "": {
      "name": "fixture",
      "dependencies": {
        "@cplieger/top": "1.0.0"
      }
    },
    "node_modules/@cplieger/top": {
      "version": "1.0.0",
      "resolved": "$URL_TOP",
$1
      "license": "Apache-2.0",
      "dependencies": {
        "@cplieger/dep": "1.0.0"
      }
    },
    "node_modules/@cplieger/top/node_modules/@cplieger/dep": {
      "version": "1.0.0",
      "resolved": "$URL_DEP",
      "integrity": "sha512-$SRI_DEP",
      "license": "Apache-2.0"
    },
    "node_modules/devonly": {
      "version": "1.0.0",
      "resolved": "$URL_DEV",
      "integrity": "sha512-$SRI_DEV",
      "dev": true,
      "license": "MIT"
    },
    "node_modules/devopt": {
      "version": "1.0.0",
      "resolved": "$URL_DEVOPT",
      "integrity": "sha512-$SRI_DEVOPT",
      "devOptional": true,
      "license": "MIT"
    }
  }
}
EOF
}
# dev_lock: a lockfile whose only package is dev-only.
dev_lock() {
  cat <<EOF
{
  "lockfileVersion": 3,
  "packages": {
    "node_modules/devonly": {
      "version": "1.0.0",
      "resolved": "$URL_DEV",
      "integrity": "sha512-$SRI_DEV",
      "dev": true
    }
  }
}
EOF
}
for c in mismatch match signal; do
  mkdir -p "$WORK/$c"
  lock "      \"integrity\": \"sha512-$SRI_TOP\"," >"$WORK/$c/package-lock.json"
done
mkdir -p "$WORK/missing" "$WORK/empty"
lock '      "integrity": "sha1-AAAAAAAAAAAAAAAAAAAAAAAAAAA=",' >"$WORK/missing/package-lock.json"
dev_lock >"$WORK/empty/package-lock.json"

# The stub appends its argv and copies the tarball named by its URL's basename from
# $CURL_BODIES to its -o path; it refuses a call with no -o or an unknown URL.
# With CURL_SIGNAL set it first sends that signal to the script, as a cancelled build step does.
cat >"$WORK/bin/curl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$CURL_ARGV"
[ -z "${CURL_SIGNAL:-}" ] || kill -s "$CURL_SIGNAL" "$PPID"
out=
url=
while [ $# -gt 0 ]; do
  [ "$1" = -o ] && out=$2
  url=$1
  shift
done
[ -n "$out" ] || exit 99
cp "$CURL_BODIES/${url##*/}" "$out" || exit 98
EOF
chmod +x "$WORK/bin/curl"

# run <case> <bodies-dir> <args...>: the script under sh, its stderr and status kept per case.
run() {
  local name=$1 bodies=$2
  shift 2
  rc=0
  PATH="$WORK/bin:$PATH" TMPDIR="$WORK/tmp" CURL_ARGV="$WORK/$name.argv" CURL_BODIES="$bodies" \
    CURL_SIGNAL="${CURL_SIGNAL:-}" sh "$SCRIPT" "$@" 2>"$WORK/$name.err" || rc=$?
}

run argc "$WORK/good"
[ "$rc" -eq 2 ] && grep -q '^usage: fetch-npm-deps.sh' "$WORK/argc.err" \
  && ok "a wrong argument count exits 2 with the usage line" \
  || no "argument count" "rc=$rc, stderr: $(cat "$WORK/argc.err")"

run missing "$WORK/good" "$WORK/missing/package-lock.json"
[ "$rc" -eq 1 ] && grep -q 'ERROR npm-integrity-missing: .* for node_modules/@cplieger/top$' "$WORK/missing.err" \
  && [ ! -e "$WORK/missing.argv" ] && [ ! -e "$WORK/missing/node_modules" ] \
  && ok "a production package with no sha512 integrity exits 1 with npm-integrity-missing before any download" \
  || no "missing integrity" "rc=$rc, curl called: $([ -e "$WORK/missing.argv" ] && echo yes || echo no), stderr: $(cat "$WORK/missing.err")"

run empty "$WORK/good" "$WORK/empty/package-lock.json"
[ "$rc" -eq 1 ] && grep -q 'ERROR npm-lock-empty' "$WORK/empty.err" && [ ! -e "$WORK/empty.argv" ] \
  && ok "a lockfile with no production package exits 1 with npm-lock-empty" \
  || no "empty lockfile" "rc=$rc, stderr: $(cat "$WORK/empty.err")"

run mismatch "$WORK/bad" "$WORK/mismatch/package-lock.json"
[ "$rc" -eq 1 ] && grep -q "ERROR npm-integrity-mismatch: $URL_TOP " "$WORK/mismatch.err" \
  && [ ! -e "$WORK/mismatch/node_modules/@cplieger/top/index.js" ] \
  && ok "a tarball off the lockfile's sha512 exits 1 with npm-integrity-mismatch and unpacks nothing" \
  || no "digest mismatch" "rc=$rc, stderr: $(cat "$WORK/mismatch.err")"

run match "$WORK/good" "$WORK/match/package-lock.json"
M=$WORK/match/node_modules
[ "$rc" -eq 0 ] && [ "$(cat "$M/@cplieger/top/index.js" 2>/dev/null)" = top ] \
  && [ "$(cat "$M/@cplieger/top/node_modules/@cplieger/dep/index.js" 2>/dev/null)" = dep ] \
  && ok "every production package, the nested transitive one included, unpacks at its lockfile path without its package/ prefix" \
  || no "matching digest" "rc=$rc, stderr: $(cat "$WORK/match.err")"

[ ! -e "$M/devonly" ] && ! grep -q devonly "$WORK/match.argv" 2>/dev/null \
  && ok "a dev-only package is neither downloaded nor unpacked" \
  || no "dev package" "argv: $(cat "$WORK/match.argv" 2>/dev/null)"

[ ! -e "$M/devopt" ] && ! grep -q devopt "$WORK/match.argv" 2>/dev/null \
  && ok "a devOptional package is neither downloaded nor unpacked" \
  || no "devOptional package" "argv: $(cat "$WORK/match.argv" 2>/dev/null)"

[ "$(grep -c -- "--retry-all-errors -fsSL -o $WORK/tmp/[^ ]*/package.tgz $REG/" "$WORK/match.argv" 2>/dev/null)" = 2 ] \
  && ok "curl retries every error and writes a temp file, never a pipe, once per production package" \
  || no "curl argv" "got: $(cat "$WORK/match.argv" 2>/dev/null)"

# A trapped signal resumes the script, so a trap that only cleans up runs on into a false mismatch.
CURL_SIGNAL=TERM run signal "$WORK/good" "$WORK/signal/package-lock.json"
[ "$rc" -ne 0 ] && [ ! -s "$WORK/signal.err" ] && [ ! -e "$WORK/signal/node_modules" ] \
  && ok "a TERM mid-download stops the script with no unpack and no false integrity error" \
  || no "signal" "rc=$rc, unpacked: $([ -e "$WORK/signal/node_modules" ] && echo yes || echo no), stderr: $(cat "$WORK/signal.err")"

[ -z "$(ls -A "$WORK/tmp")" ] \
  && ok "the temp directory is removed on every exit" \
  || no "temp cleanup" "left in TMPDIR: $(ls -A "$WORK/tmp")"

report
