#!/bin/sh
# Verify an npm tarball against static-src/package-lock.json's integrity for its URL, which
# Renovate rewrites with the version, then unpack it. curl writes a file, never a pipe: a
# --retry-all-errors retry after a partial body would hand tar the bytes twice (curl(1)).
set -eu

[ $# -eq 2 ] || {
  printf 'usage: fetch-npm-tarball.sh <tarball-url> <dest-dir>\n' >&2
  exit 2
}
url=$1
dest=$2
lock="${NPM_LOCKFILE:-$(dirname -- "$0")/../static-src/package-lock.json}"

# A lockfile v3 entry writes "integrity" on the line after "resolved".
integrity=$(awk -v want="\"resolved\": \"$url\"" '
  found {
    if ($0 ~ /"integrity": "sha512-/) { sub(/.*"integrity": "sha512-/, ""); sub(/".*/, ""); print }
    exit
  }
  index($0, want) { found = 1 }
' "$lock")
[ -n "$integrity" ] || {
  printf 'ERROR npm-integrity-missing: no sha512 integrity in %s resolves %s\n' "$lock" "$url" >&2
  exit 1
}
want=$(printf '%s' "$integrity" | base64 -d | od -An -v -tx1 | tr -d ' \n')

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
# A trapped signal resumes the script (POSIX trap), and dash skips EXIT on an untrapped one.
trap 'exit 1' INT TERM HUP
curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 \
  --retry 3 --retry-delay 5 --retry-all-errors -fsSL -o "$tmp" "$url"
printf '%s  %s\n' "$want" "$tmp" | sha512sum -c - >/dev/null || {
  printf 'ERROR npm-integrity-mismatch: %s does not match %s\n' "$url" "$lock" >&2
  exit 1
}
mkdir -p -- "$dest"
tar -xzf "$tmp" -C "$dest" --strip-components=1
