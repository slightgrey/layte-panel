//go:build unix

package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// execLogged replaces this process with the program, writing to log.
func execLogged(log *os.File, bin string, argv []string) error {
	for _, fd := range []int{1, 2} {
		if err := unix.Dup2(int(log.Fd()), fd); err != nil {
			return err
		}
	}
	return syscall.Exec(bin, argv, os.Environ())
}
