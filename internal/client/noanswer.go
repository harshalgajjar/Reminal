// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"errors"
	"fmt"
	"time"
)

// NoAnswerError is a call over a local socket (to a session, or the
// daemon's notes service) that was sent and not answered in time. On a
// machine short of memory or CPU what was sent is still done, later: a
// session reads the whole line and acts on it whether or not its caller
// still waits. So it is not a failure to try again, which would do it
// twice: it may still be done, and is checked first. It is a timeout
// still, to code that waits on the outcome itself (a sleep).
type NoAnswerError struct {
	Who  string        // who was sent it: "the session", "the notes service"
	Wait time.Duration // how long its answer was waited for
	err  error
}

func (e *NoAnswerError) Error() string {
	return fmt.Sprintf("%s got it but has not answered in %s (this machine may be busy): it may still do it, so check before asking again", e.Who, e.Wait)
}

func (e *NoAnswerError) Unwrap() error { return e.err }

// Timeout is true: its answer timed out.
func (e *NoAnswerError) Timeout() bool { return true }

// IsNoAnswer says err is a call sent and not answered in time.
func IsNoAnswer(err error) bool {
	var e *NoAnswerError
	return errors.As(err, &e)
}

// NoAnswerFrom is err, from reading the answer to a call sent to who and waited
// for wait, as a NoAnswerError when it timed out.
func NoAnswerFrom(err error, who string, wait time.Duration) error {
	var te interface{ Timeout() bool }
	if errors.As(err, &te) && te.Timeout() {
		return &NoAnswerError{Who: who, Wait: wait, err: err}
	}
	return err
}
