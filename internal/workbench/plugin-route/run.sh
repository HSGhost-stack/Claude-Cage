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
state=$(mktemp /tmp/tmp.XXXXXXXXXX)
env -0 >"$state"
printf '%s' "$PWD" >"$state.cwd"
exec sudo -n /usr/local/lib/plugin-routes/enter "$route" "$state" "$@"
