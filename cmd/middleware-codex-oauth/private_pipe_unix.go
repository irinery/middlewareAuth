//go:build darwin || linux

package main

import "syscall"

func preparePrivatePipe(fd int) error { return syscall.SetNonblock(fd, true) }
