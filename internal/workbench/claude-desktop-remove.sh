# Removes Claude Desktop's files: the package, the installation packages apt
# kept of it, and the Anthropic source and key written at installation. The
# user's sign-in, settings and conversations in the home folder stay, and so
# do the display tools other applications use.
set -euo pipefail
mkdir -p "$HOME/.config/workbench"
exec 9>"$HOME/.config/workbench/desktop-install.lock"
flock -n 9 || { echo 'Claude Desktop 正在安装或更新，请稍后再卸载。' >&2; exit 1; }
if systemctl is-active --quiet desktop-session.service; then
  echo '请先保存工作并关闭所有 Claude Desktop 窗口，再卸载。' >&2
  exit 1
fi
for desktop_dir in /run/desktop-*; do
  [ -d "$desktop_dir" ] || continue
  desktop_unit=${desktop_dir#/run/}
  [[ $desktop_unit =~ ^desktop-[0-9a-f]{24}$ ]] || continue
  [ -f "$desktop_dir/browser-only" ] && continue
  [ -f "$HOME/.local/share/desktop-apps/${desktop_unit#desktop-}/launch.lock" ] && continue
  if systemctl is-active --quiet "${desktop_unit}.service"; then
    echo '请先保存工作并关闭所有 Claude Desktop 窗口，再卸载。' >&2
    exit 1
  fi
done
sudo systemctl reset-failed desktop-session.service 2>/dev/null || :
# Whatever state an interrupted installation left the package in, purging
# clears it. Purging removes the package's system files, never the user's
# own files in the home folder.
status=$(dpkg-query -W -f='${Status}' claude-desktop 2>/dev/null || :)
if [ -n "$status" ] && [ "$status" != 'unknown ok not-installed' ]; then
  printf '正在卸载应用文件…\n'
  sudo env DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=60 purge -y claude-desktop </dev/null
fi
# The source and key that installation wrote; without them apt no longer
# asks Anthropic's repository for updates.
sudo rm -f /etc/apt/sources.list.d/claude-desktop.list /usr/share/keyrings/claude-desktop-archive-keyring.asc
sudo find /var/cache/apt/archives -maxdepth 1 -type f -name 'claude-desktop_*.deb' -delete 2>/dev/null || :
status=$(dpkg-query -W -f='${Status}' claude-desktop 2>/dev/null || :)
if [ "$status" = 'install ok installed' ]; then
  echo 'Claude Desktop 仍在环境中，卸载没有完成。' >&2
  exit 1
fi
printf 'Claude Desktop 已卸载，登录与设置保留在环境中。\n'
