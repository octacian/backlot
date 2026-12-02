//go:build darwin || linux

package cli

import (
	"golang.org/x/sys/unix"
	"os"
)

// mcpStdio makes the command's protocol pipe pollable so Close can interrupt an
// idle read/write and join both copy owners. The command exclusively owns stdio.
func mcpStdio(file *os.File) (*os.File, error) {
	fd, err := unix.Dup(int(file.Fd()))
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), file.Name()), nil
}
