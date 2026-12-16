//go:build linux

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

//go:embed rootfs.tar.gz
var rootfs []byte

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		child()
		os.Exit(0)
	}

	parent()
}

func parent() {
	cmd := exec.Command(
		"/proc/self/exe", "child",
	)

	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUTS |
			syscall.CLONE_NEWPID |
			syscall.CLONE_NEWNS |
			syscall.CLONE_NEWIPC,

		// No user namespace: setup runs as this host's root, and the app is
		// started as uid/gid 1000 (see Credential in child()).
	}

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "[-] Failed to start child: %v\n", err)
		os.Exit(1)
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func child() {
	fmt.Println("[+] Starting Child...")
	must(syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_SLAVE, ""))

	newRoot, err := os.MkdirTemp("", "empty-rootfs-")
	must(err)
	defer os.Remove(newRoot)

	fmt.Println("[+] Writing rootfs...")
	must(syscall.Mount("tmpfs", newRoot, "tmpfs", 0, "size=128M,mode=0755"))
	must(ExtractRootfsBytes(rootfs, newRoot))

	putOld := filepath.Join(newRoot, ".oldroot")
	must(os.Mkdir(putOld, 0o700))

	// Piviot
	fmt.Println("[+] Pivoting to rootfs...")
	must(syscall.PivotRoot(newRoot, putOld))
	must(os.Chdir("/"))

	// Mount proc for the new PID namespace
	must(os.MkdirAll("/proc", 0o555))
	must(syscall.Mount("proc", "/proc", "proc", 0, ""))

	must(syscall.Unmount("/.oldroot", syscall.MNT_DETACH))
	_ = os.Remove("/.oldroot")

	must(os.Chdir("/app"))

	fmt.Println("[+] Change User...")

	cmd := exec.Command(
		"/bin/ls",
		[]string{
			"-la",
			"/usr/local/bin/python3.15",
		}...,
	)

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	must(cmd.Run())

	fmt.Println("[+] Starting Python...")
	cmd = exec.Command(
		"/usr/local/bin/python",
		[]string{
			"-m", "uvicorn", "main:app",
			"--host", "0.0.0.0",
			"--port", "8080",
		}...,
	)

	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid:    1000,
			Gid:    1000,
			Groups: []uint32{},
		},
	}

	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	must(cmd.Run())
}

const AllowNonRoot = 0x775

func ExtractRootfsBytes(data []byte, destDir string) error {
	gzr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar next: %w", err)
		}

		target := filepath.Join(destDir, header.Name)

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(header.Mode)); err != nil {
				return err
			}

		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), AllowNonRoot); err != nil {
				return err
			}

			// Remove existing file/symlink if overwriting
			_ = os.Remove(target)

			outFile, err := os.OpenFile(target, os.O_CREATE|os.O_RDWR|os.O_TRUNC, os.FileMode(header.Mode))
			if err != nil {
				return err
			}

			if _, err := io.Copy(outFile, tr); err != nil {
				outFile.Close()
				return err
			}
			outFile.Close()

		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), AllowNonRoot); err != nil {
				return err
			}

			// os.Symlink fails if target already exists
			_ = os.Remove(target)

			// Use header.Linkname directly so relative/absolute rootfs links stay intact
			if err := os.Symlink(header.Linkname, target); err != nil {
				return fmt.Errorf("symlink %s -> %s: %w", target, header.Linkname, err)
			}

		case tar.TypeLink:
			if err := os.MkdirAll(filepath.Dir(target), AllowNonRoot); err != nil {
				return err
			}

			_ = os.Remove(target)

			// Hard links in tar are relative to the archive root, so join with destDir
			linkTarget := filepath.Join(destDir, header.Linkname)
			if err := os.Link(linkTarget, target); err != nil {
				return fmt.Errorf("hardlink %s -> %s: %w", target, linkTarget, err)
			}
		}
	}

	return nil
}
