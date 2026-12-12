#!/bin/bash
# SELinuxMatrix: wait until the VM answers (run as root through vm-up.ps1). Arguments: <workdir> <ssh-port> <timeout-s> <keydir> <host-dir>
# Waits for getenforce == Enforcing and `docker info` over SSH, writes the host key to <keydir>/known_hosts, prepares
# the fixture directory <host-dir> on the VM (deny, private, shared; each with a file f; mode 0777; default labels, so a
# container cannot touch them without selinux_relabel), pre-pulls busybox:1.36, and prints one line
#   READY enforce=<getenforce> docker=<server version> rocky=<VERSION_ID> secopts=<docker SecurityOptions>
set -uo pipefail
W=${1:?workdir}; PORT=${2:?port}; TMO=${3:?timeout}; KEYDIR=${4:?keydir}; HDIR=${5:?hostdir}
SSHO=(-i "$W/run/id_ed25519" -p "$PORT" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5 -o BatchMode=yes)
end=$(( $(date +%s) + TMO ))
while [ "$(date +%s)" -lt "$end" ]; do
  kill -0 "$(cat "$W/run/qemu.pid" 2>/dev/null)" 2>/dev/null || { echo "vm-wait: qemu is not running"; tail -n 20 "$W/run/serial.log" 2>/dev/null; exit 6; }
  enf=$(ssh "${SSHO[@]}" rocky@127.0.0.1 getenforce 2>/dev/null | tr -d '\r')
  if [ "$enf" = "Enforcing" ]; then
    dv=$(ssh "${SSHO[@]}" rocky@127.0.0.1 "docker info --format '{{.ServerVersion}}'" 2>/dev/null | tr -d '\r')
    if [ -n "$dv" ] && ssh "${SSHO[@]}" rocky@127.0.0.1 'test -f /var/lib/tpd-docker-ready' 2>/dev/null; then
      rv=$(ssh "${SSHO[@]}" rocky@127.0.0.1 '. /etc/os-release; echo $VERSION_ID' 2>/dev/null | tr -d '\r')
      sel=$(ssh "${SSHO[@]}" rocky@127.0.0.1 "docker info --format '{{.SecurityOptions}}'" 2>/dev/null | tr -d '\r' | tr ' ' '_')
      ssh-keyscan -p "$PORT" -t ecdsa,ed25519,rsa 127.0.0.1 2>/dev/null > "$KEYDIR/known_hosts"
      ssh "${SSHO[@]}" rocky@127.0.0.1 "sudo mkdir -p $HDIR/deny $HDIR/private $HDIR/shared && for d in deny private shared; do echo host-data | sudo tee $HDIR/\$d/f >/dev/null; done && sudo chmod -R 0777 $HDIR && docker pull -q busybox:1.36 >/dev/null" || { echo "vm-wait: fixture setup failed"; exit 7; }
      echo "READY enforce=$enf docker=$dv rocky=$rv secopts=$sel"
      exit 0
    fi
  fi
  sleep 10
done
echo "vm-wait: timed out after ${TMO}s (last getenforce='${enf:-}')"; tail -n 20 "$W/run/serial.log" 2>/dev/null
exit 8
