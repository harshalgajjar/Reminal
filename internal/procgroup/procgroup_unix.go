//go:build !windows

package procgroup

import (
	"os/exec"
	"syscall"
	"time"
)

// termGrace is how long a cancelled child's group has, once asked to end
// (SIGTERM), to end by itself before it is made to (SIGKILL). What a
// program does on its way out runs only when it is asked: a shell's EXIT
// trap lets go of the lock file it took (a version manager's rehash, run
// from a startup file), and one killed outright leaves that lock behind for
// every shell after it to wait on.
const termGrace = 1500 * time.Millisecond

// waitDelay is Wait's limit after the child exits, or after the context is
// done, before it gives up on the pipes (and kills the child itself, should
// it still be running). Longer than termGrace, so a cancelled group is ended
// by the group's own SIGKILL first, everything in it at once.
const waitDelay = termGrace + 500*time.Millisecond

func setGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error { return endGroup(cmd) }
}

func setSession(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true // its group is its session's, led by it
	cmd.Cancel = func() error { return endGroup(cmd) }
}

// endGroup asks cmd's process group to end (SIGTERM), not just the child (a
// negative pid names the group), and kills what of it is left termGrace
// later (SIGKILL). What ignores the ask is still ended. A group already gone
// by then takes the kill as no one's (ESRCH): its id is not given to another
// process while anything of the group lives.
func endGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	pgid := cmd.Process.Pid
	err := syscall.Kill(-pgid, syscall.SIGTERM)
	time.AfterFunc(termGrace, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	return err
}
