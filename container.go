//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

const (
	// tmpfsOptions sizes the in-memory filesystem the rootfs is extracted to.
	// Maybe we can have the size dynamic based on the tar?
	tmpfsOptions = "size=128M,mode=0755"

	// The app runs from appDir as an unprivileged user.
	appDir = "/app"
	appUID = 1000
	appGID = 1000
)

// appCommand is the process started inside the container. It is the same CMD
// line in the Dockerfile.
//
// TODO: Figure out the command from the Dockerfile?
var appCommand = []string{
	"/usr/local/bin/python", "-m", "uvicorn", "main:app",
	"--host", "0.0.0.0",
	"--port", "8080",
}

// parent re-executes this binary as the child in new UTS, PID, mount and IPC
// namespaces and waits for it to exit.
func parent() error {
	return run(exec.Command("/proc/self/exe", childArg), &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUTS |
			syscall.CLONE_NEWPID |
			syscall.CLONE_NEWNS |
			syscall.CLONE_NEWIPC,
	})
}

// child runs inside the new namespaces: it builds the root filesystem,
// switches to it and runs the app.
func child() error {
	fmt.Println("[+] Starting child...")
	newRoot, err := setupRoot()
	if err != nil {
		return err
	}

	fmt.Println("[+] Pivoting to rootfs...")
	if err := pivotInto(newRoot); err != nil {
		return err
	}

	fmt.Println("[+] Starting app...")
	cmd := exec.Command(appCommand[0], appCommand[1:]...)
	cmd.Dir = appDir

	return run(cmd, &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: appUID, Gid: appGID},
	})
}

// run starts cmd with attr and the current stdio, and waits for it.
func run(cmd *exec.Cmd, attr *syscall.SysProcAttr) error {
	cmd.SysProcAttr = attr
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// setupRoot mounts a tmpfs and extracts the embedded rootfs into it,
// returning the path of the new root.
func setupRoot() (string, error) {
	// Stop mount changes made here from propagating back to the host.
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_SLAVE, ""); err != nil {
		return "", fmt.Errorf("make / a slave mount: %w", err)
	}

	// pivot_root needs the new root to be a mount point.
	newRoot := os.TempDir()
	if err := syscall.Mount("tmpfs", newRoot, "tmpfs", 0, tmpfsOptions); err != nil {
		return "", fmt.Errorf("mount tmpfs on %s: %w", newRoot, err)
	}

	fmt.Println("[+] Writing rootfs...")
	if err := extractRootfs(rootfs, newRoot); err != nil {
		return "", fmt.Errorf("extract rootfs: %w", err)
	}

	return newRoot, nil
}

// pivotInto makes newRoot the root of this mount namespace, removes all
// access to the host filesystem and mounts /proc for the new PID namespace.
func pivotInto(newRoot string) error {
	if err := os.Chdir(newRoot); err != nil {
		return fmt.Errorf("chdir %s: %w", newRoot, err)
	}

	// Create a new root "/" and stack the old (host) root on top of it.
	if err := syscall.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}

	// Detach the host filesystem
	if err := syscall.Unmount(".", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("unmount old root: %w", err)
	}

	os.Chdir("/")

	// Mount proc for the new PID namespace. docker export always includes
	// an empty /proc, so the mount point already exists.
	if err := syscall.Mount("proc", "/proc", "proc", 0, ""); err != nil {
		return fmt.Errorf("mount /proc: %w", err)
	}

	return nil
}
