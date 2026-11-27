// SPDX-License-Identifier: MPL-2.0

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// path is the physical source, name is the normal (live) archive path.
type archiveEntry struct{ path, name string }

type mountRecord struct {
	Target string
	FSRoot string
	Device string `json:"maj:min"`
	FSType string
}

type lvmSnapshot struct {
	origin, size, name string
	sources            []archiveEntry
}

func output(command string, args ...string) (string, error) {
	cmd := exec.Command(command, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %v: %w: %s", command, args, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(data)), nil
}

var lvName = regexp.MustCompile(`^[a-zA-Z0-9_+][a-zA-Z0-9_+.\-]*/[a-zA-Z0-9_+][a-zA-Z0-9_+.\-]*$`)
var snapshotSize = regexp.MustCompile(`^[1-9][0-9]*[mMgGtT]$`)

// Discover and validate all source mounts before stopping any writer.
func prepareSnapshot(c *Config) (*lvmSnapshot, error) {
	if c.BackupLVMOrigin == "" && c.BackupLVMSize == "" {
		return nil, nil
	}
	if !lvName.MatchString(c.BackupLVMOrigin) || !snapshotSize.MatchString(c.BackupLVMSize) || c.BackupFromSnapshot {
		return nil, errors.New("LVM mode requires BACKUP_LVM_ORIGIN=VG/LV and BACKUP_LVM_SIZE (e.g. 4G), and conflicts with BACKUP_FROM_SNAPSHOT")
	}
	ids, err := output("lvs", "--noheadings", "-o", "lv_attr,lv_kernel_major,lv_kernel_minor", c.BackupLVMOrigin)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(ids)
	if len(fields) != 3 || len(fields[0]) < 5 || !strings.ContainsRune("-omr", rune(fields[0][0])) || fields[0][4] != 'a' {
		return nil, fmt.Errorf("expected an active classic LVM origin at %s", c.BackupLVMOrigin)
	}
	table, err := output("findmnt", "--kernel", "--list", "--json", "--output", "TARGET,FSROOT,MAJ:MIN,FSTYPE")
	if err != nil {
		return nil, err
	}
	var info struct{ Filesystems []mountRecord }
	if err = json.Unmarshal([]byte(table), &info); err != nil {
		return nil, err
	}
	sources, err := snapshotSources(c.BackupSources, strings.Join(fields[1:], ":"), info.Filesystems)
	if err != nil {
		return nil, err
	}
	vg, _, _ := strings.Cut(c.BackupLVMOrigin, "/")
	return &lvmSnapshot{origin: c.BackupLVMOrigin, size: c.BackupLVMSize, name: vg + "/dvb-" + strings.ToLower(rand.Text()), sources: sources}, nil
}

func snapshotSources(base, device string, mounts []mountRecord) ([]archiveEntry, error) {
	base = filepath.Clean(base)
	if !filepath.IsAbs(base) || base == "/" {
		return nil, fmt.Errorf("invalid backup source directory %s", base)
	}
	selected := map[string]string{}
	for _, m := range mounts {
		if m.Target != base && !strings.HasPrefix(m.Target, base+"/") {
			continue
		}
		if m.FSType != "ext4" || m.Device != device || !filepath.IsAbs(m.FSRoot) || (m.Target != base && filepath.Dir(m.Target) != base) {
			return nil, fmt.Errorf("unsupported or nested source mount at %s: expected ext4 on device %s", m.Target, device)
		}
		if _, ok := selected[m.Target]; ok {
			return nil, fmt.Errorf("stacked source mount at %s", m.Target)
		}
		selected[m.Target] = m.FSRoot
	}
	if root, ok := selected[base]; ok {
		if len(selected) != 1 {
			return nil, errors.New("nested source mounts under mounted backup root")
		}
		return []archiveEntry{{root, base}}, nil
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no source mounts under %s", base)
	}
	var sources []archiveEntry
	for _, e := range entries {
		name := filepath.Join(base, e.Name())
		root, ok := selected[name]
		if !ok {
			return nil, fmt.Errorf("%s must be mounted from the snapshot origin", name)
		}
		sources = append(sources, archiveEntry{root, name})
	}
	return sources, nil
}

func (snap *lvmSnapshot) create() error {
	_, name, _ := strings.Cut(snap.name, "/")
	_, err := output("lvcreate", "--snapshot", "--size", snap.size, "--name", name, "--monitor", "n", "--noudevsync", snap.origin)
	return err
}

// Host udev can publish the friendly VG/LV symlink asynchronously. devtmpfs
// exposes the kernel device as soon as the device mapper activates the LV.
func snapshotDevice(name string) (string, error) {
	ids, err := output("lvs", "--noheadings", "-o", "lv_kernel_major,lv_kernel_minor", name)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(ids)
	if len(fields) != 2 {
		return "", fmt.Errorf("cannot identify snapshot device for %s", name)
	}
	target, err := os.Readlink("/sys/dev/block/" + strings.Join(fields, ":"))
	if err != nil {
		return "", err
	}
	return filepath.Join("/dev", filepath.Base(target)), nil
}

func (snap *lvmSnapshot) archive(s *script) (err error) {
	dir, err := os.MkdirTemp("", "dvb-lvm-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(dir)) }()
	device, err := snapshotDevice(snap.name)
	if err != nil {
		return err
	}
	if _, err = output("mount", "-t", "ext4", "-o", "ro,nodev,nosuid,noexec", device, dir); err != nil {
		return err
	}
	defer func() { _, uerr := output("umount", dir); err = errors.Join(err, uerr) }()
	var roots []archiveEntry
	for _, src := range snap.sources {
		path := filepath.Join(dir, src.path)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if resolved != path {
			return fmt.Errorf("snapshot source %s contains a symlink", src.path)
		}
		roots = append(roots, archiveEntry{path, src.name})
	}
	if err = s.createArchive(roots); err != nil {
		return err
	}
	attr, err := output("lvs", "--noheadings", "-o", "lv_attr", snap.name)
	if err != nil {
		return err
	}
	if len(attr) < 5 || attr[0] != 's' || attr[4] != 'a' {
		return fmt.Errorf("invalid snapshot %s (lv_attr %q)", snap.name, attr)
	}
	return nil
}

// Always restart everything successfully stopped, including on partial stop failures.
func (s *script) whileStopped(action func() error) (err error) {
	restart, err := s.stopContainersAndServices()
	defer func() {
		if restartErr := restart(); restartErr != nil {
			err = errors.Join(err, fmt.Errorf("restarting containers and services: %w", restartErr))
		}
	}()
	if err != nil {
		return err
	}
	return action()
}

func (s *script) archiveVolumes() (err error) {
	snap, err := prepareSnapshot(s.c)
	if err != nil {
		return err
	}
	if snap == nil {
		return s.whileStopped(func() error { return s.createArchive(nil) })
	}
	created := false
	defer func() {
		if created {
			_, rmErr := output("lvremove", "--yes", "--noudevsync", snap.name)
			err = errors.Join(err, rmErr)
		}
	}()
	if err = s.withLabeledCommands("lvm", func() error {
		return s.whileStopped(func() error {
			err := snap.create()
			created = err == nil
			return err
		})
	})(); err != nil {
		return err
	}
	s.logger.Info(fmt.Sprintf("Reading backup from LVM snapshot %s.", snap.name))
	return snap.archive(s)
}
