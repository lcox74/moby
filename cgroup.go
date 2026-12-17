//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// cgroupParent is the cgroup v2 directory every moby container is grouped
// under. Each run gets its own leaf named after the parent's host PID, so
// htop's CGROUP column and systemd-cgls show the app as /moby/<pid>.
//
// I'll probably change how I want this to work so its more static to the
// application as I don't want Moby to orchestrate multiple containers.
const cgroupParent = "/sys/fs/cgroup/moby"

// cgroup is a cgroup v2 leaf that holds every process of one container.
type cgroup struct {
	path string
	fd   *os.File
}

// newCgroup creates the leaf cgroup for this run and opens it, so the child
// can be cloned straight into it (SysProcAttr.UseCgroupFD).
func newCgroup() (*cgroup, error) {
	if err := os.MkdirAll(cgroupParent, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", cgroupParent, err)
	}

	path := filepath.Join(cgroupParent, strconv.Itoa(os.Getpid()))
	if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}

	fd, err := os.Open(path)
	if err != nil {
		os.Remove(path)
		return nil, fmt.Errorf("open %s: %w", path, err)
	}

	return &cgroup{path: path, fd: fd}, nil
}

// remove kills anything left in the cgroup and deletes it.
func (c *cgroup) remove() error {
	c.fd.Close()
	return syscall.Rmdir(c.path)
}
