// SPDX-License-Identifier: MPL-2.0
package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"filippo.io/age"
)

// Keep large archives off the origin LV while its snapshot is active.
func (s *script) streamEncryptedSnapshot() error {
	if s.c.BackupLVMOrigin == "" || len(s.storages) != 1 || s.c.GpgPassphrase != "" || s.c.GpgPublicKeyRing != "" {
		return errors.New("LVM streaming requires a single SSH destination, LVM and age encryption")
	}
	dst, ok := s.storages[0].(interface {
		Publish(string, func(io.Writer) error) (int64, error)
	})
	if !ok {
		return errors.New("LVM streaming requires SSH storage")
	}
	recipients, err := s.getConfiguredAgeRecipients()
	if err != nil {
		return err
	}
	name := filepath.Base(s.file) + ".age"
	size, err := dst.Publish(name, func(w io.Writer) error {
		encrypted, err := age.Encrypt(w, recipients...)
		if err != nil {
			return err
		}
		s.streamOutput = encrypted
		defer func() { s.streamOutput = nil }()
		err = s.withLabeledCommands(lifecyclePhaseArchive, s.archiveVolumes)()
		return errors.Join(err, encrypted.Close())
	})
	if err != nil {
		return fmt.Errorf("streaming snapshot: %w", err)
	}
	s.stats.BackupFile = BackupFileStats{Size: uint64(size), Name: name}
	s.logger.Info(fmt.Sprintf("Uploaded a copy of backup %s via encrypted LVM streaming (%d bytes).", name, size), "storage", "SSH")
	return nil
}
