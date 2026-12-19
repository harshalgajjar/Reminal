// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"reminal/internal/session"
)

// A session slow to answer its sleep (a heavy agent in front on a loaded
// machine) answered after the CLI's control deadline, then slept as asked:
// `reminal sleep` said "i/o timeout" as if the sleep had failed, while the
// session was asleep with its record. A sleep's word is its outcome: asleep
// with its mark is done; still running with no mark is "it has not
// answered", never a refusal and never a vanished session.

// timeoutErr is what a control read past its deadline returns.
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "read unix @->/tmp/reminal-0/.sX: i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// slowSession is a stand-in session process (a child the test ends) with
// its active record.
func slowSession(t *testing.T, id string) *exec.Cmd {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	if err := session.WriteActive(session.Active{ID: id, PIN: "424242", PID: cmd.Process.Pid}); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func stubSleepControl(t *testing.T, f func(pid int, cmd string, d time.Duration) (string, error)) {
	t.Helper()
	was, wasWait := sleepControl, sleepAnswerWait
	t.Cleanup(func() { sleepControl, sleepAnswerWait = was, wasWait })
	sleepControl = f
	sleepAnswerWait = 3 * time.Second
}

func TestASleepAnsweredLateIsDoneWhenTheSessionSlept(t *testing.T) {
	const id = "SLOWS001"
	cmd := slowSession(t, id)
	marked := make(chan error, 1)
	stubSleepControl(t, func(pid int, _ string, _ time.Duration) (string, error) {
		// It answers after the deadline: the CLI's read times out, and the
		// session goes on to sleep (its mark, then it ends).
		go func() {
			time.Sleep(300 * time.Millisecond)
			marked <- session.MarkAsleep(id, session.Asleep{SleptAt: time.Now(), Why: "asked"})
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}()
		return "", timeoutErr{}
	})
	err := SleepSession(id, false)
	if merr := <-marked; merr != nil {
		t.Fatalf("the stand-in could not mark itself asleep: %v", merr)
	}
	if err != nil {
		t.Fatalf("the session slept, yet the sleep said: %v", err)
	}
}

func TestASleepUnansweredSaysItIsStillAwakeNotRefused(t *testing.T) {
	const id = "SLOWS002"
	slowSession(t, id)
	stubSleepControl(t, func(int, string, time.Duration) (string, error) { return "", timeoutErr{} })
	err := SleepSession(id, false)
	if err == nil {
		t.Fatal("a session that never answered and is still running was called asleep")
	}
	if errors.As(err, new(ErrWouldLose)) {
		t.Fatalf("an unanswered sleep was said as a refusal: %v", err)
	}
	if !strings.Contains(err.Error(), "still awake") || strings.Contains(err.Error(), "i/o timeout") {
		t.Fatalf("its words: %q, want that it is still awake, not a socket error", err)
	}
	if session.IsAsleep(id) {
		t.Fatal("marked asleep")
	}
}
