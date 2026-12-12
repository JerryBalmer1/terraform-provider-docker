#!/bin/bash
# SELinuxMatrix: boot the Rocky Linux 9 cloud image under KVM inside the WSL Ubuntu distro (run as root through
# vm-up.ps1). Arguments: <workdir> <image-name> <image-sha256> <ssh-port> <mem-mb> <cpus> <keydir>
# Installs qemu and cloud-image tools when missing, downloads the pinned image once into <workdir>/cache (checked
# against the SHA-256 pinned in reference/SOURCES.md), creates a throw-away overlay disk, a key pair for this run
# (private key copied to <keydir>) and a cloud-init seed, and starts qemu daemonized. Never touches anything else.
set -euo pipefail
W=${1:?workdir}; IMG=${2:?image}; SHA=${3:?sha}; PORT=${4:?port}; MEM=${5:?mem}; CPUS=${6:?cpus}; KEYDIR=${7:?keydir}
NAME=tpd-selinux
[ -e /dev/kvm ] || { echo "vm-up: /dev/kvm is missing in this WSL distro (nested virtualization off)"; exit 3; }
if ! command -v qemu-system-x86_64 >/dev/null || ! command -v qemu-img >/dev/null || ! command -v cloud-localds >/dev/null \
   || ! command -v ssh >/dev/null || ! command -v curl >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq qemu-system-x86 qemu-utils cloud-image-utils openssh-client curl
fi
if pgrep -f "qemu-system.*-name $NAME" >/dev/null; then echo "vm-up: a $NAME qemu is already running; run vm-down first"; exit 4; fi
mkdir -p "$W/cache" "$W/run" "$KEYDIR"
BASE="$W/cache/$IMG"
have=""; [ -f "$BASE" ] && have=$(sha256sum "$BASE" | cut -d' ' -f1)
if [ "$have" != "$SHA" ]; then
  echo "vm-up: downloading $IMG"
  curl -fL --retry 3 -o "$BASE.part" "https://dl.rockylinux.org/pub/rocky/9/images/x86_64/$IMG"
  got=$(sha256sum "$BASE.part" | cut -d' ' -f1)
  if [ "$got" != "$SHA" ]; then rm -f "$BASE.part"; echo "vm-up: SHA-256 mismatch for $IMG (got $got, want $SHA)"; exit 5; fi
  mv "$BASE.part" "$BASE"
fi
rm -f "$W/run/overlay.qcow2" "$W/run/seed.iso" "$W/run/id_ed25519" "$W/run/id_ed25519.pub" "$W/run/qemu.pid"
qemu-img create -q -f qcow2 -F qcow2 -b "$BASE" "$W/run/overlay.qcow2" 20G
ssh-keygen -q -t ed25519 -N '' -C tpd-selinux-run -f "$W/run/id_ed25519"
PUB=$(cat "$W/run/id_ed25519.pub")
cat > "$W/run/user-data" <<UD
#cloud-config
users:
  - default
  - name: rocky
    sudo: ALL=(ALL) NOPASSWD:ALL
    groups: [wheel]
    shell: /bin/bash
    ssh_authorized_keys:
      - $PUB
ssh_pwauth: false
write_files:
  # SELinux stays enforcing (the image default); the daemon must label containers and bind mounts itself.
  - path: /etc/docker/daemon.json
    content: |
      {"selinux-enabled": true}
runcmd:
  - [ sh, -c, "dnf -y install dnf-plugins-core && dnf config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo" ]
  - [ sh, -c, "dnf -y install docker-ce docker-ce-cli containerd.io" ]
  - [ sh, -c, "systemctl enable --now docker && usermod -aG docker rocky && touch /var/lib/tpd-docker-ready" ]
UD
printf 'instance-id: tpd-selinux-%s\nlocal-hostname: tpd-selinux\n' "$(date +%s)" > "$W/run/meta-data"
cloud-localds "$W/run/seed.iso" "$W/run/user-data" "$W/run/meta-data"
qemu-system-x86_64 -name $NAME -enable-kvm -cpu host -smp "$CPUS" -m "$MEM" -display none \
  -serial "file:$W/run/serial.log" -daemonize -pidfile "$W/run/qemu.pid" \
  -drive "file=$W/run/overlay.qcow2,if=virtio,format=qcow2" -drive "file=$W/run/seed.iso,if=virtio,format=raw" \
  -netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$PORT-:22" -device virtio-net-pci,netdev=n0
cp "$W/run/id_ed25519" "$KEYDIR/id_ed25519"
echo "vm-up: qemu started (pid $(cat "$W/run/qemu.pid")), ssh 127.0.0.1:$PORT"
