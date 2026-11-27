---
title: Back up volumes from an LVM snapshot
layout: default
parent: How Tos
---

# Back up volumes from an LVM snapshot

Use this mode on a Linux Docker Engine when the data to archive resides on a single ext4 filesystem on a classic LVM logical volume. The scheduler and backup destinations use the regular Offen settings. Configure each backup job with its own stop label and label all writers that must be quiescent together.

```yaml
services:
  app:
    image: example/app
    volumes:
      - data:/var/lib/app
    labels:
      docker-volume-backup.stop-during-backup: example

  backup:
    image: ghcr.io/ritter-ai/docker-volume-backup:lvm-2
    restart: unless-stopped
    privileged: true
    environment:
      BACKUP_CRON_EXPRESSION: "20 4 * * *"
      BACKUP_STOP_DURING_BACKUP_LABEL: example
      BACKUP_STOP_DURING_BACKUP_NO_RESTART_LABEL: example-no-restart
      BACKUP_LVM_ORIGIN: ubuntu-vg/ubuntu-lv
      BACKUP_LVM_SIZE: 8G
    volumes:
      - data:/backup/data:ro
      - /lib/modules:/lib/modules:ro
      - /dev:/dev
      - /run/lock/lvm:/run/lock/lvm
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - archives:/archive
volumes:
  data:
  archives:
```

The backup container needs host-level trust to manage the device mapper, see block devices, mount the snapshot in its own mount namespace and coordinate with the host's LVM locks. This example assumes local LVM locking at the path shown. The read-only kernel module tree lets LVM load the snapshot target on the first run after a reboot. Deploy only a reviewed image. Configure the destination, credentials, time zone, retention and encryption as for a regular backup.

Mount each source directly under `BACKUP_SOURCES` (default `/backup`), or mount a single source at that path. The backup checks the filesystem and device of each mount before stopping writers. An unexpected file, a nested mount or a source on a different filesystem fails the job. Select just the durable data needed for a restore. Normal backup paths and exclusion rules apply.

1. Stop the same labeled containers and services as an ordinary backup.
2. Create a uniquely named copy-on-write snapshot. Immediately run the normal restart logic, including when snapshot creation fails.
3. Mount the snapshot read-only, archive the selected paths, check snapshot validity, unmount it and release its space.
4. Continue with the configured encryption, storage and retention. An archive or snapshot error aborts the run before upload and pruning.

`BACKUP_LVM_SIZE` reserves free extents in the volume group for changed blocks on the **entire origin LV** while packing. Size the reserve for peak writes during that window, including temporary archive writes on the origin. Concurrent jobs need space for each active snapshot. The size accepts positive integral M, G or T units. Thin provisioning, XFS and multi-LV consistency groups are outside this mode. Omit both LVM settings to use ordinary backup operation.

Allow sufficient Docker stop grace time to finish an active job. After a host crash or forced kill, inspect service status and `lvs -o lv_name,origin,lv_attr,data_percent` for stale `dvb-*` snapshots. Confirm ownership, that the run has ended and the snapshot is unmounted before removing one. Backups can be restored using the usual archive procedure, including on a system without LVM.

For an archive larger than the available snapshot reserve, set `BACKUP_LVM_SSH_STREAM=true` with a single SSH destination and age encryption. This streams the compressed, encrypted archive into a randomly named partial file on SFTP. The final archive name appears only after snapshot validation and remote close. Transport failures require a new run; a lost connection may leave a hidden partial file. Allow for writes across the origin during the entire upload. Local process/copy hooks and upload retries apply to staged archives only.

Use service-scoped `docker-volume-backup.lvm-pre` and `docker-volume-backup.lvm-post` hooks for a graceful worker drain. They run around stop, snapshot creation and restart, before reading the snapshot. A successful pre-hook is paired with the post-hook even if snapshot creation fails.
