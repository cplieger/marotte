#!/usr/bin/env bash
# scripts/fetch-npm-tarball.sh is the image build's only integrity gate on the npm tarballs, and a
# healthy build takes none of its refusals. It runs as a whole script under sh (dash in the Debian
# builder) against a fixture lockfile and a curl stub that serves a fixture tarball.
# Lint directives:
#   SC2015 - `[ cond ] && ok || no` cannot mis-fire: lib.sh's ok/no always return 0.
# shellcheck disable=SC2015
set -u

# shellcheck source-path=SCRIPTDIR
. "$(dirname -- "$0")/lib.sh"
new_workdir >/dev/null

# Overridable so a red-check can point the test at a mutated /tmp copy.
SCRIPT="${MAROTTE_FETCH_NPM_TARBALL:-$REPO_ROOT/scripts/fetch-npm-tarball.sh}"
[ -r "$SCRIPT" ] || {
  printf 'harness error: fetch-npm-tarball.sh is not readable at %s\n' "$SCRIPT" >&2
  exit 1
}

URL=https://registry.npmjs.org/@cplieger/fixture/-/fixture-1.0.0.tgz
mkdir -p "$WORK/good/package" "$WORK/bad/package" "$WORK/bin" "$WORK/tmp"
printf 'good\n' >"$WORK/good/package/index.js"
printf 'tampered\n' >"$WORK/bad/package/index.js"
tar -czf "$WORK/good.tgz" -C "$WORK/good" package
tar -czf "$WORK/bad.tgz" -C "$WORK/bad" package
INTEGRITY=$(openssl dgst -sha512 -binary "$WORK/good.tgz" | base64 -w0)
[ ${#INTEGRITY} -eq 88 ] || {
  printf 'harness error: could not compute the fixture sha512 (%s)\n' "$INTEGRITY" >&2
  exit 1
}
cat >"$WORK/package-lock.json" <<EOF
{
  "lockfileVersion": 3,
  "packages": {
    "node_modules/@cplieger/fixture": {
      "version": "1.0.0",
      "resolved": "$URL",
      "integrity": "sha512-$INTEGRITY"
    }
  }
}
EOF

# The stub records its argv and copies $CURL_BODY to its -o path; it refuses a call with no -o.
# With CURL_SIGNAL set it first sends that signal to the script, as a cancelled build step does.
cat >"$WORK/bin/curl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >"$CURL_ARGV"
[ -z "${CURL_SIGNAL:-}" ] || kill -s "$CURL_SIGNAL" "$PPID"
out=
while [ $# -gt 0 ]; do
  [ "$1" = -o ] && out=$2
  shift
done
[ -n "$out" ] || exit 99
cp "$CURL_BODY" "$out"
EOF
chmod +x "$WORK/bin/curl"

# run <case> <body> <args...>: the script under sh, its stderr and status kept per case.
run() {
  local name=$1 body=$2
  shift 2
  rc=0
  PATH="$WORK/bin:$PATH" TMPDIR="$WORK/tmp" NPM_LOCKFILE="$WORK/package-lock.json" \
    CURL_ARGV="$WORK/$name.argv" CURL_BODY="$body" CURL_SIGNAL="${CURL_SIGNAL:-}" \
    sh "$SCRIPT" "$@" 2>"$WORK/$name.err" || rc=$?
}

run argc "$WORK/good.tgz" "$URL"
[ "$rc" -eq 2 ] && grep -q '^usage: fetch-npm-tarball.sh' "$WORK/argc.err" \
  && ok "a wrong argument count exits 2 with the usage line" \
  || no "argument count" "rc=$rc, stderr: $(cat "$WORK/argc.err")"

run missing "$WORK/good.tgz" "${URL%.tgz}-other.tgz" "$WORK/missing-dest"
[ "$rc" -eq 1 ] && grep -q 'ERROR npm-integrity-missing' "$WORK/missing.err" \
  && [ ! -e "$WORK/missing.argv" ] && [ ! -e "$WORK/missing-dest" ] \
  && ok "a URL the lockfile lacks exits 1 with npm-integrity-missing before any download" \
  || no "missing integrity" "rc=$rc, curl called: $([ -e "$WORK/missing.argv" ] && echo yes || echo no), stderr: $(cat "$WORK/missing.err")"

run mismatch "$WORK/bad.tgz" "$URL" "$WORK/mismatch-dest"
[ "$rc" -eq 1 ] && grep -q 'ERROR npm-integrity-mismatch' "$WORK/mismatch.err" \
  && [ ! -e "$WORK/mismatch-dest" ] \
  && ok "a tarball off the lockfile's sha512 exits 1 with npm-integrity-mismatch and unpacks nothing" \
  || no "digest mismatch" "rc=$rc, stderr: $(cat "$WORK/mismatch.err")"

run match "$WORK/good.tgz" "$URL" "$WORK/match-dest"
[ "$rc" -eq 0 ] && [ "$(cat "$WORK/match-dest/index.js" 2>/dev/null)" = good ] \
  && ok "a tarball matching the lockfile's sha512 unpacks without its package/ prefix" \
  || no "matching digest" "rc=$rc, stderr: $(cat "$WORK/match.err")"

grep -q -- "--retry-all-errors -fsSL -o $WORK/tmp/[^ ]* $URL\$" "$WORK/match.argv" 2>/dev/null \
  && ok "curl retries every error and writes a temp file, never a pipe" \
  || no "curl argv" "got: $(cat "$WORK/match.argv" 2>/dev/null)"

# A trapped signal resumes the script, so a trap that only cleans up runs on into a false mismatch.
CURL_SIGNAL=TERM run signal "$WORK/good.tgz" "$URL" "$WORK/signal-dest"
[ "$rc" -ne 0 ] && [ ! -s "$WORK/signal.err" ] && [ ! -e "$WORK/signal-dest" ] \
  && ok "a TERM mid-download stops the script with no unpack and no false integrity error" \
  || no "signal" "rc=$rc, unpacked: $([ -e "$WORK/signal-dest" ] && echo yes || echo no), stderr: $(cat "$WORK/signal.err")"

[ -z "$(ls -A "$WORK/tmp")" ] \
  && ok "the downloaded temp file is removed on every exit" \
  || no "temp cleanup" "left in TMPDIR: $(ls -A "$WORK/tmp")"

report
