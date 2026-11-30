#!/bin/bash
# Runs a program in a plugin credential's network namespace, as the caller,
# with the caller's environment, folder and standard streams:
#   run <route> -- program [arguments...]
# Every connection of the program goes through the credential's node; the
# namespace has no other way out.
set -euo pipefail
usage() { echo "usage: run <route> -- program [arguments...]" >&2; exit 2; }
route=${1:-}
[[ $route =~ ^[0-9a-f]{24}$ ]] || usage
[[ ${2:-} == -- ]] || usage
shift 2
(( $# > 0 )) || usage
if ! test -e "/run/netns/net-$route"; then
  echo "the route of this credential is not ready; ask for it again" >&2
  exit 75
fi
# Snapshots an earlier run could not hand over (it was killed before the
# program started) hold the caller's environment: remove the caller's own.
find /tmp -maxdepth 1 -name 'plugin-route.*' -user "$(id -u)" -mmin +1 -delete 2>/dev/null || true
if ! sudo -n true 2>/dev/null; then
  echo "running in the route needs sudo without a password" >&2
  exit 77
fi
state=$(mktemp /tmp/plugin-route.XXXXXXXXXX)
# Removed on every way out of this script; once it hands over, the next
# step removes it on failure, and restore.py before the program runs.
trap 'rm -f -- "$state" "$state.cwd"' EXIT
env -0 >"$state"
printf '%s' "$PWD" >"$state.cwd"
trap - EXIT
exec sudo -n /usr/local/lib/plugin-routes/enter "$route" "$state" "$@"
