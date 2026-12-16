//go:build linux

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// extractRootfs unpacks the gzipped tar in data into destDir. Every path is
// resolved through an os.Root, so no entry or link can land outside destDir.
func extractRootfs(data []byte, destDir string) error {
	gzr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer gzr.Close()

	root, err := os.OpenRoot(destDir)
	if err != nil {
		return err
	}
	defer root.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err != nil {
			if err == io.EOF {
				return nil
			}

			return fmt.Errorf("tar next: %w", err)
		}

		if err := extractEntry(root, tr, hdr); err != nil {
			return fmt.Errorf("%s: %w", hdr.Name, err)
		}
	}
}

// extractEntry writes the single archive entry hdr, whose contents are read
// from tr, into root.
func extractEntry(root *os.Root, tr *tar.Reader, hdr *tar.Header) error {
	mode := os.FileMode(hdr.Mode).Perm()

	if hdr.Typeflag == tar.TypeDir {
		return root.MkdirAll(hdr.Name, mode)
	}

	if !slices.Contains([]byte{tar.TypeReg, tar.TypeSymlink, tar.TypeLink}, hdr.Typeflag) {
		return nil
	}

	if err := root.MkdirAll(filepath.Dir(hdr.Name), 0o755); err != nil {
		return err
	}

	// Replace anything already at the path: Symlink and Link fail if it exists.
	_ = root.Remove(hdr.Name)

	switch hdr.Typeflag {
	case tar.TypeReg:
		f, _ := root.OpenFile(hdr.Name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		defer f.Close()

		_, err := io.Copy(f, tr)
		return err

	case tar.TypeSymlink:
		// Linkname is stored as-is, so absolute links still point inside the
		// container once it has pivoted.
		return root.Symlink(hdr.Linkname, hdr.Name)

	default:
		// Hard link names are relative to the archive root.
		return root.Link(hdr.Linkname, hdr.Name)
	}
}
