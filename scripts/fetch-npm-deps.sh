#!/bin/sh
# Unpack every package a package-lock.json marks neither dev nor devOptional (needed only by a dev
# dependency and an optional peer), transitive ones included, into the node_modules/ beside it, each tarball checked against its sha512 integrity before tar sees it.
# The lockfile is the only pin, so a bump that adds a dependency brings it into the image.
# curl writes a file, never a pipe: a --retry-all-errors retry after a partial body would hand
# tar the bytes twice (curl(1)).
set -eu

[ $# -eq 1 ] || {
  printf 'usage: fetch-npm-deps.sh <package-lock.json>\n' >&2
  exit 2
}
lock=$1
root=$(dirname -- "$lock")

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# A trapped signal resumes the script (POSIX trap), and dash skips EXIT on an untrapped one.
trap 'exit 1' INT TERM HUP

# npm writes lockfile v3 with two-space indents: a package is a four-space "node_modules/" key,
# its fields sit at six spaces and its object closes at four. Every entry is checked before
# the first download.
awk -v lock="$lock" '
  /^    "node_modules\// { path = $0; sub(/^    "/, "", path); sub(/".*/, "", path); url = ""; sri = ""; dev = 0; next }
  path == "" { next }
  /^      "resolved": "/ { url = $0; sub(/^      "resolved": "/, "", url); sub(/".*/, "", url) }
  /^      "integrity": "sha512-/ { sri = $0; sub(/^      "integrity": "sha512-/, "", sri); sub(/[" ].*/, "", sri) }
  /^      "dev(Optional)?": true/ { dev = 1 }
  /^    }/ {
    if (!dev && (url == "" || sri == "")) {
      printf "ERROR npm-integrity-missing: %s has no resolved URL with a sha512 integrity for %s\n", lock, path > "/dev/stderr"
      bad = 1
    } else if (!dev) print path, url, sri
    path = ""
  }
  END { exit bad }
' "$lock" >"$tmp/packages"
[ -s "$tmp/packages" ] || {
  printf 'ERROR npm-lock-empty: %s lists no production package\n' "$lock" >&2
  exit 1
}

while read -r path url sri; do
  curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 \
    --retry 7 --retry-max-time 150 --retry-all-errors -fsSL -o "$tmp/package.tgz" "$url"
  want=$(printf '%s' "$sri" | base64 -d | od -An -v -tx1 | tr -d ' \n')
  printf '%s  %s\n' "$want" "$tmp/package.tgz" | sha512sum -c - >/dev/null || {
    printf 'ERROR npm-integrity-mismatch: %s does not match %s\n' "$url" "$lock" >&2
    exit 1
  }
  mkdir -p -- "$root/$path"
  tar -xzf "$tmp/package.tgz" -C "$root/$path" --strip-components=1
done <"$tmp/packages"
