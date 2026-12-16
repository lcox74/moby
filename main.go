//go:build linux

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

//go:embed rootfs.tar.gz
var rootfs []byte

// childArg is the argument the binary re-executes itself with to run the
// container side of the setup inside the new namespaces.
const childArg = "child"

func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == childArg {
		err = child()
	} else {
		err = parent()
	}

	os.Exit(exitCode(err))
}

// exitCode maps err to a process exit status.
func exitCode(err error) int {
	if err == nil {
		return 0
	}

	// Probably should offset the error code to show that it is from the child
	//
	// TODO: decide how to do this
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}

	fmt.Fprintf(os.Stderr, "[-] %v\n", err)
	return 1
}
