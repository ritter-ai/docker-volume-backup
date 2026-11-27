#!/bin/sh
# SPDX-License-Identifier: MPL-2.0
# Run as root on a disposable Linux Docker host with LVM and loop devices.
set -eu
image=${1:?pass the locally built image tag}
work=$(mktemp -d)
vg="dvb-test-${work##*.}"
loop=
created_vg=
writer="$vg-writer"

cleanup() {
  docker rm -f "$writer" >/dev/null 2>&1 || true
  if mountpoint -q "$work/source"; then umount "$work/source" || return 1; fi
  if [ -n "$loop" ]; then
    if [ "$created_vg" = yes ]; then vgremove -ff -y "$vg" || return 1; fi
    losetup -d "$loop" || return 1
  fi
  rm -rf "$work"
}
trap cleanup EXIT
mkdir "$work/source" "$work/archive" "$work/restore"
truncate -s 192M "$work/pv"
loop=$(losetup --find --show "$work/pv")
vgcreate "$vg" "$loop"
created_vg=yes
lvcreate -L 128M -n origin "$vg"
mkfs.ext4 -q "/dev/$vg/origin"
mount "/dev/$vg/origin" "$work/source"
mkdir "$work/source/chats" "$work/source/vault"
echo key > "$work/source/vault/example"
echo cache > "$work/source/chats/cache"

docker run -d --name "$writer" --stop-timeout 1 \
  --label "docker-volume-backup.stop-during-backup=$vg" \
  -v "$work/source/chats:/data" --entrypoint sh "$image" -ec '
    if test -e /data/state; then echo resumed >/data/state; else echo original >/data/state; fi
    exec sleep 3600'
for _ in $(seq 1 30); do [ -s "$work/source/chats/state" ] && break; sleep 1; done
test "$(cat "$work/source/chats/state")" = original

run_backup() {
  docker run --rm --privileged -v /lib/modules:/lib/modules:ro -v /dev:/dev -v /run/lock/lvm:/run/lock/lvm \
    -v /var/run/docker.sock:/var/run/docker.sock:ro \
    -v "$work/source/chats:/backup/chats:ro" -v "$work/source/vault:/backup/vault:ro" \
    -v "$work/archive:/archive" -e BACKUP_FILENAME=fixture.tar.gz \
    -e 'BACKUP_EXCLUDE_REGEXP=^/backup/chats/cache$' \
    -e "BACKUP_LVM_ORIGIN=$vg/origin" -e "BACKUP_LVM_SIZE=$1" \
    -e "BACKUP_STOP_DURING_BACKUP_LABEL=$vg" -e "BACKUP_STOP_DURING_BACKUP_NO_RESTART_LABEL=$vg-skip" \
    --entrypoint backup "$image"
}

run_backup 16M
tar xzf "$work/archive/fixture.tar.gz" -C "$work/restore"
test "$(cat "$work/source/chats/state")" = resumed
test "$(cat "$work/restore/backup/chats/state")" = original
test "$(cat "$work/restore/backup/vault/example")" = key
test ! -e "$work/restore/backup/chats/cache"
test "$(lvs --noheadings -o lv_name "$vg" | xargs)" = origin

mv "$work/archive/fixture.tar.gz" "$work/first.tar.gz"
if run_backup 120M; then echo 'Expected insufficient free extents' >&2; exit 1; fi
test "$(docker inspect -f '{{.State.Running}}' "$writer")" = true
test ! -e "$work/archive/fixture.tar.gz"
test "$(lvs --noheadings -o lv_name "$vg" | xargs)" = origin
