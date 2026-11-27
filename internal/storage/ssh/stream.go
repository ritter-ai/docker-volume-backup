// SPDX-License-Identifier: MPL-2.0
package ssh

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
)

type countWriter struct {
	io.Writer
	size int64
}

func (w *countWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.size += int64(n)
	return n, err
}

// Publish exposes only a complete, validated archive under the final name.
func (b *sshStorage) Publish(name string, write func(io.Writer) error) (int64, error) {
	c, ok := b.sftpClient.(sftpConnection)
	if !ok {
		return 0, errors.New("missing SFTP session")
	}
	if err := c.MkdirAll(b.DestinationPath); err != nil {
		return 0, err
	}
	temp := path.Join(b.DestinationPath, ".partial-"+rand.Text())
	file, err := c.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = c.Remove(temp)
		}
	}()
	written := &countWriter{Writer: file}
	buf := bufio.NewWriterSize(written, 4<<20)
	err = write(buf)
	if err == nil {
		err = buf.Flush()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return 0, err
	}
	info, err := c.Stat(temp)
	if err != nil {
		return 0, err
	}
	if info.Size() == 0 || info.Size() != written.size {
		return 0, fmt.Errorf("unexpected encrypted archive size")
	}
	if err = c.Rename(temp, path.Join(b.DestinationPath, name)); err != nil {
		return 0, err
	}
	committed = true
	return info.Size(), nil
}
