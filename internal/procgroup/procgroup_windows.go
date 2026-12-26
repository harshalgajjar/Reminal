//go:build windows

package procgroup

import (
	"os/exec"
	"time"
)

// waitDelay is Wait's limit after the child exits, or after the context is
// done, before it kills the child and gives up on the pipes.
const waitDelay = time.Second

// Windows has no process groups to kill as one; the default Cancel kills
// the child and WaitDelay stops the wait on whatever it left behind.
func setGroup(cmd *exec.Cmd) {}

// No sessions either: as setGroup.
func setSession(cmd *exec.Cmd) {}
