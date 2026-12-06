//go:build unix

package cli

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

const managedOpenserpSupported = true

func isolateOpenserpProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func stopOpenserpProcess(process *os.Process, exited <-chan struct{}) {
	select {
	case <-exited:
		return
	default:
	}
	// Give OpenSERP a chance to drain and close its browser pool. The
	// separate group lets forced cleanup reach its children as well.
	_ = process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
		select {
		case <-exited:
			return
		default:
			_ = syscall.Kill(-process.Pid, syscall.SIGKILL)
			<-exited
		}
	}
}
