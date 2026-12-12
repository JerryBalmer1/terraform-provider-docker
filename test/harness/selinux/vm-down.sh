#!/bin/bash
# SELinuxMatrix: stop the VM and delete its throw-away files (run as root through vm-down.ps1). Argument: <workdir>
# Leaves the cached base image. Safe to run when nothing is running.
W=${1:?workdir}
if [ -f "$W/run/qemu.pid" ]; then kill "$(cat "$W/run/qemu.pid")" 2>/dev/null; fi
pkill -f 'qemu-system.*-name tpd-selinux' 2>/dev/null
for i in 1 2 3 4 5 6 7 8 9 10; do pgrep -f 'qemu-system.*-name tpd-selinux' >/dev/null || break; sleep 1; done
pkill -KILL -f 'qemu-system.*-name tpd-selinux' 2>/dev/null
rm -rf "${W:?}/run"
if pgrep -f 'qemu-system.*-name tpd-selinux' >/dev/null; then echo "vm-down: a qemu process is still running"; exit 1; fi
echo "vm-down: done"
