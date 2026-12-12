#!/bin/bash
set -eu
# PHONE_APP names a plugin desktop application's instance, whose display the
# root helper looked up; without it the view attaches to Claude Desktop.
if [[ -n ${PHONE_APP:-} ]]; then
  [[ $PHONE_APP =~ ^[0-9a-f]{24}$ && ${PHONE_DISPLAY:-} =~ ^[0-9]{1,4}$ ]]
  export DISPLAY=":$PHONE_DISPLAY" XAUTHORITY="/run/desktop-$PHONE_APP/Xauthority"
else
  export DISPLAY=:78 XAUTHORITY=/run/desktop-session/Xauthority
fi
export XDG_RUNTIME_DIR=/run/phone-desktop
exec /usr/bin/python3 /usr/local/lib/phone-desktop/view.py "$@"
