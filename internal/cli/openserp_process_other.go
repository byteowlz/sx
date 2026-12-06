//go:build !unix

package cli

import (
	"os"
	"os/exec"
)

const managedOpenserpSupported = false

func isolateOpenserpProcess(*exec.Cmd) {}

func stopOpenserpProcess(*os.Process, <-chan struct{}) {}
