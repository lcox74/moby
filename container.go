//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
)

const (
	// tmpfsOptions sizes the in-memory filesystem the rootfs is extracted to.
	// Maybe we can have the size dynamic based on the tar?
	tmpfsOptions = "size=128M,mode=0755"

	// The app runs from appDir as an unprivileged user.
	appDir = "/app"

	// On the host that runs this, probably create a user for 1000 so it shows as
	// a nonroot user.
	//
	//   useradd --system --no-create-home --shell /usr/sbin/nologin \
	//	         --uid 1000 --user-group nonroot
	//
	// This is optional as it is only for making the process show the user name
	// instead of just the user id 1000.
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

const (
	// childArgv0 is the argv[0] the child is started with, so ps and htop
	// show it as "moby: container child" and not "/proc/self/exe child". This
	// is just more cosmetics.
	childArgv0 = "moby: container"

	// childComm is the child's kernel process name (/proc/<pid>/comm). More
	// cosmetics.
	childComm = "moby-init"
)

// parent re-executes this binary as the child in new UTS, PID, mount and IPC
// namespaces, inside its own cgroup, and waits for it to exit.
func parent() error {
	cmd := exec.Command("/proc/self/exe", childArg)
	cmd.Args[0] = childArgv0

	attr := &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUTS |
			syscall.CLONE_NEWPID |
			syscall.CLONE_NEWNS |
			syscall.CLONE_NEWIPC,
	}

	// The cgroup groups the whole container under /moby/<pid>. This is just a
	// start for a later feature of limiting resources.
	cg, err := newCgroup()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[!] Running without a cgroup: %v\n", err)
	} else {
		attr.UseCgroupFD = true
		attr.CgroupFD = int(cg.fd.Fd())

		defer cg.remove()
	}

	// Stay alive on SIGINT/SIGTERM and pass them to the child, so the
	// deferred cgroup cleanup still runs when the container is stopped.
	//
	// TODO: there is probably a better way of dealing with this
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)

	cmd.SysProcAttr = attr
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case sig := <-sigs:
			cmd.Process.Signal(sig)
		case err := <-done:
			return err
		}
	}
}

// setComm sets this process's kernel name.
func setComm(name string) error {
	return os.WriteFile("/proc/self/comm", []byte(name), 0)
}

// child runs inside the new namespaces: it builds the root filesystem,
// switches to it and runs the app.
func child() error {
	if err := setComm(childComm); err != nil {
		fmt.Fprintf(os.Stderr, "[!] Could not set process name: %v\n", err)
	}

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
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return "", fmt.Errorf("make / a private mount: %w", err)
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

	if err := mountProc(newRoot); err != nil {
		return "", err
	}

	return newRoot, nil
}

// mountProc mounts a proc for the new PID namespace at newRoot/proc.
// Make sure we run this before the pivot otherwise it will fail.
func mountProc(newRoot string) error {
	return syscall.Mount(
		"proc", filepath.Join(newRoot, "proc"),
		"proc",
		uintptr(syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC),
		"",
	)
}

// pivotInto makes newRoot the root of this mount namespace and removes all
// access to the host filesystem.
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

	return nil
}
