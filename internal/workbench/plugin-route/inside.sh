#!/bin/bash
# As root, inside the namespaces: hides the resolver and bus sockets that
# would answer from outside the namespace, then becomes the caller again.
set -eu
state=$1
trap 'rm -f -- "$state" "$state.cwd"' EXIT
mount --make-rprivate /
for endpoint in /run/systemd/resolve/io.systemd.Resolve /run/nscd/socket /run/dbus/system_bus_socket; do
  if [ -S "$endpoint" ]; then mount --bind /dev/null "$endpoint"; fi
done
trap - EXIT
exec setpriv --reuid="$SUDO_UID" --regid="$SUDO_GID" --init-groups python3 -I /usr/local/lib/plugin-routes/restore.py "$@"
