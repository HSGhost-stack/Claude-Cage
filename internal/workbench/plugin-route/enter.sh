#!/bin/bash
# As root: enters the namespace of a route, and a private mount namespace.
set -euo pipefail
route=${1:-}; state=${2:-}
[[ $state =~ ^/tmp/plugin-route\.[A-Za-z0-9]+$ ]] || exit 2
[[ ${SUDO_UID:-} =~ ^[0-9]+$ && ${SUDO_GID:-} =~ ^[0-9]+$ ]] || exit 2
# The state must be the caller's own, not a file someone else left.
[[ $(stat -c %u "$state") == "$SUDO_UID" && $(stat -c %u "$state.cwd") == "$SUDO_UID" ]] || exit 2
# From here on the snapshot is the caller's: removed on any failure.
trap 'rm -f -- "$state" "$state.cwd"' EXIT
[[ $route =~ ^[0-9a-f]{24}$ ]] || exit 2
test -e "/run/netns/net-$route" || exit 75
shift 2
trap - EXIT
exec ip netns exec "net-$route" unshare -m /usr/local/lib/plugin-routes/inside "$state" "$@"
