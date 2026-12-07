# shellcheck shell=bash
# Installed as /opt/marotte/identity.sh and sourced by entrypoint.sh and the sshhosts test boundary.

# OpenSSH reads the home of getpwuid(getuid()), not $HOME, and exits 255 when the uid has no passwd
# row. For a non-root uid whose row is missing or names another home, this maps the uid to $HOME
# through nss_wrapper and exports the three variables every child inherits. $1 is the passwd and
# group directory (default /etc). Root is never mapped: its row is fixed at /config/home.
ensure_identity() {
  local etc=${1:-/etc} uid gid row name dir lib=/opt/marotte/libnss_wrapper.so prev=${LD_PRELOAD-}
  uid=$(id -u) && gid=$(id -g) || return 0
  if [ "$uid" = 0 ]; then
    [ "$HOME" = /config/home ] \
      || printf 'level=warn msg="root'"'"'s home is fixed at /config/home; SSH hosts stay off" component=identity\n' >&2
    return 0
  fi
  # A passwd field cannot hold `:` or a newline, and ssh needs an absolute home.
  if [[ $HOME != /* || $HOME == *:* || $HOME == *$'\n'* ]]; then
    _identity_off
    return 0
  fi
  row=$(getent passwd "$uid")
  [ "$(_passwd_home "$row")" = "$HOME" ] && return 0
  name=${row%%:*}
  if [ -z "$name" ]; then
    name=marotte
    getent passwd marotte >/dev/null && name=marotte-$uid
  fi
  dir=$HOME/.cache/marotte/nss
  if ! { mkdir -p "$dir" && chmod 700 "$dir" \
    && awk -F: -v u="$uid" '$3 != u' "$etc/passwd" >"$dir/passwd.tmp" \
    && printf '%s:x:%s:%s::%s:/bin/bash\n' "$name" "$uid" "$gid" "$HOME" >>"$dir/passwd.tmp" \
    && cp "$etc/group" "$dir/group.tmp" \
    && { awk -F: -v g="$gid" '$3 == g {f = 1} END {exit !f}' "$dir/group.tmp" \
      || printf '%s:x:%s:\n' "$name" "$gid" >>"$dir/group.tmp"; } \
    && chmod 644 "$dir/passwd.tmp" "$dir/group.tmp" \
    && mv -f "$dir/passwd.tmp" "$dir/passwd" && mv -f "$dir/group.tmp" "$dir/group"; }; then
    _identity_off
    return 0
  fi
  export NSS_WRAPPER_PASSWD=$dir/passwd NSS_WRAPPER_GROUP=$dir/group
  export LD_PRELOAD=$lib${prev:+ $prev}
  row=$(getent passwd "$uid")
  [ "$(_passwd_home "$row")" = "$HOME" ] && return 0
  unset NSS_WRAPPER_PASSWD NSS_WRAPPER_GROUP
  if [ -n "$prev" ]; then export LD_PRELOAD=$prev; else unset LD_PRELOAD; fi
  _identity_off
  return 0
}

# A builtin parse: once LD_PRELOAD names the wrapper, every external command loads it.
_passwd_home() {
  local _ home
  IFS=: read -r _ _ _ _ _ home _ <<<"$1"
  printf '%s' "$home"
}

_identity_off() {
  printf 'level=warn msg="ssh cannot see this uid'"'"'s home; SSH hosts stay off" uid=%s component=identity\n' "$(id -u)" >&2
}
