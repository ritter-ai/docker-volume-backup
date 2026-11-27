// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSnapshotSources(t *testing.T) {
	base := t.TempDir()
	child := filepath.Join(base, "a volume")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	const dev = "253:0"
	volume := mountRecord{child, "/docker/volumes/example/_data", dev, "ext4"}
	parent := mountRecord{base, "/data", dev, "ext4"}
	for _, tt := range []struct {
		name    string
		records []mountRecord
		want    []archiveEntry // nil means the configuration must be rejected.
	}{
		{"child volume", []mountRecord{volume}, []archiveEntry{{volume.FSRoot, child}}},
		{"single mount", []mountRecord{parent}, []archiveEntry{{"/data", base}}},
		{"nested mounts", []mountRecord{parent, volume}, nil},
		{"stacked mounts", []mountRecord{volume, volume}, nil},
		{"unmounted child", nil, nil},
		{"wrong device", []mountRecord{{child, "/data", "8:1", "ext4"}}, nil},
		{"wrong filesystem", []mountRecord{{child, "/data", dev, "xfs"}}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := snapshotSources(base, dev, tt.records)
			if tt.want == nil {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestIncompleteSnapshotConfig(t *testing.T) {
	for _, c := range []Config{
		{BackupLVMSize: "8G"}, {BackupLVMOrigin: "vg/data"},
		{BackupLVMSize: "8G", BackupLVMOrigin: "/dev/vg/data"},
		{BackupLVMSize: "100%FREE", BackupLVMOrigin: "vg/data"},
		{BackupLVMSize: "8G", BackupLVMOrigin: "vg/data", BackupFromSnapshot: true},
	} {
		if _, err := prepareSnapshot(&c); err == nil {
			t.Fatal("expected invalid configuration error")
		}
	}
	snap, err := prepareSnapshot(&Config{})
	if snap != nil || err != nil {
		t.Fatal("LVM must be opt-in")
	}
}
