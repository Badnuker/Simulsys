#!/bin/sh
# Executed by sudo unshare. No veth to the host, inherited Docker socket,
# firewall edits or runner traffic interruption. Verify both namespaces before
# mounting anything. PID 1 is the runner's init, not a nested shell.
set -eu
[ "$(id -u)" = 0 ] && [ -n "${SUDO_UID:-}" ] || exit 1
for ns in net mnt; do
    original=$(readlink "/proc/1/ns/$ns")
    current=$(readlink "/proc/self/ns/$ns")
    [ "$original" != "$current" ] || exit 1
done
[ "$(ip -o link show | wc -l)" = 1 ] && ip link show lo >/dev/null || exit 1
mount --make-rprivate /
mount -t tmpfs -o mode=0755 tmpfs /run
[ ! -e /var/run/docker.sock ] && [ ! -e /run/containerd/containerd.sock ] || exit 1
ip link set lo up
readlink /proc/self/ns/net > /run/simulsys-netns
work=$(mktemp -d /var/tmp/simulsys-dockerd.XXXXXXXX)
cleanup() {
    if [ -n "${daemon:-}" ]; then
        kill "$daemon" 2>/dev/null || true
        wait "$daemon" || true
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
printf '{}\n' > /run/daemon.json
dockerd --config-file=/run/daemon.json --host=unix:///var/run/docker.sock --group="$(id -gn "$SUDO_UID")" \
    --data-root="$work/data" --exec-root=/run/docker --pidfile=/run/docker.pid \
    --exec-opt=native.cgroupdriver=cgroupfs --storage-driver=overlay2 >"$work/daemon.log" 2>&1 &
daemon=$!
i=0
until docker --config /run/client --host unix:///var/run/docker.sock info >/dev/null 2>&1; do
    i=$((i + 1))
    if ! kill -0 "$daemon" || [ "$i" -ge 60 ]; then
        echo 'Disposable offline Docker Engine did not become ready.' >&2
        exit 1
    fi
    sleep 1
done
setpriv --reuid="$SUDO_UID" --regid="$SUDO_GID" --init-groups env -i SIMULSYS_PRIVATE_ENGINE=1 "$@"
