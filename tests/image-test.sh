#!/usr/bin/env bash
# Boots the image the way the example compose runs it (uid 1000, read-only root) and checks the PATH
# a login shell gets there. Usage: tests/image-test.sh [IMAGE] (default: ci-smoke:latest)
set -euo pipefail

IMAGE="${1:-ci-smoke:latest}"
NAME="smoke-marotte-login-$$"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  docker logs "$NAME" 2>&1 | tail -25 >&2 || true
  exit 1
}
cleanup() {
  docker rm -f "$NAME" "$NAME-ssh1000" "$NAME-ssh4242" "$NAME-sshmoved" "$NAME-sshroot" "$NAME-store" "$NAME-bare" "$NAME-version" >/dev/null 2>&1 || true
  docker volume rm -f "$NAME-config" >/dev/null 2>&1 || true
}
trap 'exit 143' TERM HUP
trap cleanup EXIT

command -v docker >/dev/null 2>&1 || fail "docker is required"
docker image inspect "$IMAGE" >/dev/null 2>&1 || fail "image $IMAGE not found"
image_path=$(docker image inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$IMAGE" | sed -n 's/^PATH=//p')
[ -n "$image_path" ] || fail "image $IMAGE sets no PATH"

got=$(timeout 30 docker run --rm --name "$NAME-version" --network none -e BUILD_VERSION=v9.8.7-made-up "$IMAGE" version) || fail "the version command failed or did not end"
[ "$got" = v9.8.7-made-up ] || fail "the version command of an image with BUILD_VERSION printed '$got'"
got=$(timeout 30 docker run --rm --name "$NAME-version" --network none "$IMAGE" version) || fail "the version command failed or did not end"
case "$got" in
  dev | v[0-9]*) ;;
  *) fail "the version command printed '$got'" ;;
esac
printf 'ok   the version command names the build and ends\n'

# No network, so the first boot's kiro-cli download fails at once rather than fetching it. The
# moved tools folder makes the boot's PATH differ from the image's.
docker run -d --name "$NAME" --network none --user 1000:1000 --read-only \
  --tmpfs /tmp:rw,exec,nosuid,nodev,size=64m,mode=1777 \
  --tmpfs /config:rw,uid=1000,gid=1000,mode=755 \
  --tmpfs /workspace:rw,uid=1000,gid=1000,mode=755 \
  --tmpfs /uploads:rw,uid=1000,gid=1000,mode=755 \
  -e MAROTTE_TOOLS_DIR=/config/moved \
  "$IMAGE" >/dev/null || fail "docker run failed"

# Starts the browser Shell panel's `bash --login` the way the server does, with the server's own
# environment, and prints the server's PATH, a line feed, then the login shell's. The server is
# tini's child; a healthcheck's /app/marotte is not.
# shellcheck disable=SC2016 # expanded inside the container
as_server_child='
for p in /proc/[0-9]*; do
  [ "$(readlink "$p/exe" 2>/dev/null)" = /app/marotte ] || continue
  { read -r _ _ _ ppid _ <"$p/stat"; } 2>/dev/null || continue
  [ "$(readlink "/proc/$ppid/exe" 2>/dev/null)" = /usr/bin/tini ] || continue
  mapfile -d "" env <"$p/environ"
  for kv in "${env[@]}"; do
    case "$kv" in PATH=*) printf "%s\n" "${kv#PATH=}" ;; esac
  done
  exec env -i "${env[@]}" bash --login -c "printf %s \"\$PATH\"" </dev/null
done
exit 3
'
deadline=$(($(date +%s) + 60))
until out=$(docker exec -u 1000:1000 "$NAME" bash -c "$as_server_child" 2>/dev/null); do
  [ "$(docker inspect -f '{{.State.Running}}' "$NAME" 2>/dev/null)" = true ] || fail "the container exited during boot"
  [ "$(date +%s)" -lt "$deadline" ] || fail "no server process within 60 s"
  sleep 1
done
server_path=${out%%$'\n'*}
login_path=${out#*$'\n'}
case ":$server_path:" in
  *:/config/moved/bin:*) ;;
  *) fail "the server's PATH does not search the moved tools folder: $server_path" ;;
esac
[ "$login_path" = "$server_path" ] \
  || fail "a uid 1000 login shell the server starts has PATH '$login_path', want the boot's '$server_path'"
printf 'ok   a uid 1000 login shell the server starts on a read-only root gets the boot PATH, moved tools folder included\n'

got=$(docker exec -u 1000:1000 "$NAME" bash -lc 'printf %s "$PATH"' </dev/null) || fail "docker exec bash -l failed"
[ "$got" = "$image_path" ] || fail "a uid 1000 docker exec login shell has PATH '$got', want the image's '$image_path'"
printf 'ok   a uid 1000 docker exec login shell gets the image PATH\n'

# ssh and ssh-keygen read getpwuid's home and exit 255 for a uid with no passwd row, so every
# supported uid must resolve to $HOME (identity.sh, login-path.sh, marotte-env).
start_ssh_box() { # name user home
  docker run -d --name "$1" --network none --user "$2" --read-only -e HOME="$3" \
    --tmpfs /tmp:rw,exec,nosuid,nodev,size=64m,mode=1777 \
    --tmpfs /config:rw,mode=777 --tmpfs /data:rw,mode=777 \
    --tmpfs /workspace:rw,mode=777 --tmpfs /uploads:rw,mode=777 \
    "$IMAGE" >/dev/null || fail "docker run $1 failed"
  local deadline=$(($(date +%s) + 60)) logs
  until docker exec "$1" test -e /proc/1/exe 2>/dev/null && logs=$(docker logs "$1" 2>&1) && grep -q 'msg=' <<<"$logs"; do
    [ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null)" = true ] || fail "$1 exited during boot"
    [ "$(date +%s)" -lt "$deadline" ] || fail "$1 logged nothing within 60 s"
    sleep 1
  done
}
known_hosts_of() { # name user cmd...
  local name=$1 user=$2
  shift 2
  docker exec -u "$user" "$name" "$@" </dev/null 2>&1 | sed -n 's/^userknownhostsfile \([^ ]*\).*/\1/p'
}
check_ssh_box() { # name user home
  local got
  got=$(known_hosts_of "$1" "$2" bash -lc 'ssh -G -F none x')
  [ "$got" = "$3/.ssh/known_hosts" ] || fail "uid ${2%%:*}: ssh -G names '$got', want $3/.ssh/known_hosts"
  docker exec -u "$2" "$1" bash -lc "ssh-keygen -q -t ed25519 -N '' -f /tmp/k && ssh-keygen -y -P '' -f /tmp/k >/dev/null" </dev/null \
    || fail "uid ${2%%:*}: ssh-keygen generate or read-back failed"
  # shellcheck disable=SC2016 # expanded inside the container
  docker exec -u "$2" "$1" bash -lc 'mkdir -p ~/.ssh/.marotte && printf "Include .marotte/marotte.conf\n" >~/.ssh/config \
    && printf "Host web1\n  User deploy\n" >~/.ssh/.marotte/marotte.conf' </dev/null || fail "uid ${2%%:*}: writing the config fixture failed"
  got=$(docker exec -u "$2" "$1" bash -lc 'ssh -G web1' </dev/null 2>&1 | sed -n 's/^user //p')
  [ "$got" = deploy ] || fail "uid ${2%%:*}: ssh -G web1 user is '$got', want the managed block's deploy"
}

start_ssh_box "$NAME-ssh1000" 1000:1000 /config/home
check_ssh_box "$NAME-ssh1000" 1000:1000 /config/home
printf 'ok   uid 1000 runs ssh -G, ssh-keygen and the managed Include against /config/home\n'

start_ssh_box "$NAME-ssh4242" 4242:4242 /config/home
check_ssh_box "$NAME-ssh4242" 4242:4242 /config/home
got=$(docker exec -u 4242:4242 "$NAME-ssh4242" bash -lc 'getent passwd 4242' </dev/null | cut -d: -f6)
[ "$got" = /config/home ] || fail "uid 4242: a login shell's getent home is '$got', want /config/home"
printf 'ok   uid 4242, absent from /etc/passwd, is mapped to /config/home for ssh and login shells\n'

start_ssh_box "$NAME-sshmoved" 1000:1000 /data/home
docker exec -u 1000:1000 "$NAME-sshmoved" mkdir -p /data/home </dev/null || fail "mkdir /data/home failed"
got=$(known_hosts_of "$NAME-sshmoved" 1000:1000 bash -lc 'ssh -G -F none x')
[ "$got" = /data/home/.ssh/known_hosts ] || fail "moved HOME: a login shell's ssh -G names '$got'"
got=$(known_hosts_of "$NAME-sshmoved" 1000:1000 marotte-env ssh -G -F none x)
[ "$got" = /data/home/.ssh/known_hosts ] || fail "moved HOME: marotte-env ssh -G names '$got'"
# The documented boundary: a bare exec bypasses both the entrypoint and login-path.sh.
got=$(known_hosts_of "$NAME-sshmoved" 1000:1000 ssh -G -F none x)
[ "$got" = /config/home/.ssh/known_hosts ] || fail "moved HOME: a bare exec's ssh -G names '$got', want the image row's"
printf 'ok   with HOME=/data/home, bash -l and marotte-env map uid 1000 there; a bare exec keeps /config/home\n'

start_ssh_box "$NAME-sshroot" 0:0 /data/home
deadline=$(($(date +%s) + 60))
until logs=$(docker logs "$NAME-sshroot" 2>&1) && grep -qF 'msg="ssh hosts disabled" reason="root_home_mismatch:' <<<"$logs"; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    docker logs "$NAME-sshroot" 2>&1 | tail -25 >&2 || true
    fail "root with HOME=/data/home: no root_home_mismatch line within 60 s"
  fi
  sleep 1
done
# The gate runs before the listener binds, so /api/ssh is asked only once the server listens.
until logs=$(docker logs "$NAME-sshroot" 2>&1) && grep -qF 'msg="Kiro Web UI listening"' <<<"$logs"; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    docker logs "$NAME-sshroot" 2>&1 | tail -25 >&2 || true
    fail "root with HOME=/data/home: the server did not listen within 60 s"
  fi
  sleep 1
done
got=$(docker exec "$NAME-sshroot" curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:9847/api/ssh </dev/null || true)
[ "$got" = 404 ] || fail "root with HOME=/data/home: /api/ssh answered $got, want 404"
printf 'ok   root with a moved HOME keeps SSH hosts off (root_home_mismatch, /api/ssh 404)\n'

# `docker compose run` hands its words to the entrypoint, which gives them to marotte and starts nothing else.
docker volume create "$NAME-config" >/dev/null || fail "docker volume create failed"
docker run --rm --user 0:0 --entrypoint chown -v "$NAME-config:/config" "$IMAGE" 1000:1000 /config || fail "chown /config failed"
on_config=(--network none --user 1000:1000 --read-only --tmpfs "/tmp:rw,exec,nosuid,nodev,size=64m,mode=1777"
  --tmpfs "/workspace:rw,uid=1000,gid=1000,mode=755" --tmpfs "/uploads:rw,uid=1000,gid=1000,mode=755" -v "$NAME-config:/config")
store() { docker run --rm "${on_config[@]}" "$IMAGE" store "$@" 2>&1; }
api() { docker exec "$NAME-store" curl -sf "$@" </dev/null; }
start_store() {
  docker run -d --name "$NAME-store" "${on_config[@]}" "$IMAGE" >/dev/null || fail "docker run $NAME-store failed"
  local deadline=$(($(date +%s) + 60))
  until api -o /dev/null http://127.0.0.1:9847/api/chats 2>/dev/null; do
    if [ "$(date +%s)" -ge "$deadline" ]; then
      docker logs "$NAME-store" 2>&1 | tail -25 >&2 || true
      fail "$NAME-store did not list its chats within 60 s"
    fi
    sleep 1
  done
}
stop_store() {
  docker stop "$NAME-store" >/dev/null || fail "docker stop $NAME-store failed"
  docker rm "$NAME-store" >/dev/null || fail "docker rm $NAME-store failed"
}
new_chat() { # name
  api -o /dev/null -H 'Content-Type: application/json' -d "{\"type\":\"create_chat\",\"payload\":{\"name\":\"$1\"}}" \
    http://127.0.0.1:9847/api/command || fail "create_chat $1 failed"
}
start_store
new_chat before
if got=$(store backup); then fail "store backup worked beside a running marotte: $got"; fi
grep -qF 'marotte is running' <<<"$got" || fail "store backup beside a running marotte says: $got"
stop_store
got=$(store backup) || fail "store backup failed: $got"
backup=$(grep -o 'marotte-chats-[^ ]*\.db' <<<"$got" | head -1)
[ -n "$backup" ] || fail "store backup names no file: $got"
start_store
new_chat after
if got=$(store restore "$backup"); then fail "store restore worked beside a running marotte: $got"; fi
grep -qF 'marotte is running' <<<"$got" || fail "store restore beside a running marotte says: $got"
stop_store
got=$(store restore "$backup") || fail "store restore failed: $got"
start_store
got=$(api http://127.0.0.1:9847/api/chats) || fail "listing the chats after the restore failed"
stop_store
if ! grep -qF '"name":"before"' <<<"$got" || grep -qF '"name":"after"' <<<"$got"; then
  fail "after the restore the chats are $got, want the one from before the backup alone"
fi
printf 'ok   store backup and store restore bring the chats back, and refuse beside a running marotte\n'

if got=$(timeout 60 docker run --rm --name "$NAME-bare" --network none --user 0:0 "$IMAGE" 2>&1); then
  fail "marotte started although nobody mounted /config: $got"
fi
grep -qF 'the data folder is not mounted' <<<"$got" || fail "a start with no /config mounted says: $got"
printf 'ok   with no /config mounted marotte does not start, and says why\n'

printf 'marotte image smoke: ok\n'
