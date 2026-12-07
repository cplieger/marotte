# shellcheck shell=sh
# Installed as /etc/profile.d/10-marotte-path.sh. Debian's /etc/profile assigns PATH for every uid,
# dropping the tools folder, and sources this file after it. MAROTTE_LOGIN_PATH is the boot's PATH,
# which entrypoint.sh's load_boot_paths hands the server's tree; a shell started outside that tree,
# such as `docker exec`, gets the image's ENV PATH.
PATH=${MAROTTE_LOGIN_PATH:-/config/tools/bin:/config/tools/go/bin:/config/home/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin}
export PATH
# The image ENV's self-update switch, for a login shell started from a cleared environment.
KIRO_NO_AUTO_UPDATE=1
export KIRO_NO_AUTO_UPDATE
# A uid identity.sh mapped at boot gets the same nss_wrapper view in a shell the entrypoint never
# started, such as `docker exec -u <uid> bash -l`; identity.sh's ensure_identity owns the mapping.
_marotte_load_identity() {
  _marotte_nss=$HOME/.cache/marotte/nss
  _marotte_uid=$(id -u)
  if [ -z "${NSS_WRAPPER_PASSWD:-}" ] && [ -r "$_marotte_nss/passwd" ] && [ -r "$_marotte_nss/group" ] \
    && [ "$(getent passwd "$_marotte_uid" | cut -d: -f6)" != "$HOME" ] \
    && awk -F: -v u="$_marotte_uid" -v h="$HOME" '$3 == u && $6 == h {f = 1} END {exit !f}' "$_marotte_nss/passwd"; then
    NSS_WRAPPER_PASSWD=$_marotte_nss/passwd
    NSS_WRAPPER_GROUP=$_marotte_nss/group
    LD_PRELOAD=/opt/marotte/libnss_wrapper.so${LD_PRELOAD:+ $LD_PRELOAD}
    export NSS_WRAPPER_PASSWD NSS_WRAPPER_GROUP LD_PRELOAD
  fi
  unset _marotte_nss _marotte_uid
}
_marotte_load_identity
unset -f _marotte_load_identity
