//go:build !linux

// Package vfsagent mounts a Mac share over FUSE on Linux hosts.
package vfsagent

import "errors"

// Run is only supported on Linux.
func Run(sock, mnt string) error {
	return errors.New("vfsagent: FUSE mount is only supported on linux")
}
