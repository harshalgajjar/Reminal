// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"errors"
	"fmt"
	"io"
)

// ErrNotAtComputer is pair's refusal over a remote session or in session 0
// (atThisComputer): the code is shown only to someone at the computer.
var ErrNotAtComputer = errors.New("pair runs only at this computer, not over a remote session")

// installedNotPairedWords is what an install that finished says when its
// pairing code cannot be shown where it ran. %[1]s is the computer's name.
const installedNotPairedWords = `Installed. Full control is set up on %[1]s, but no device can use it yet.
The pairing code shows only at the computer itself, not over a remote session.
At %[1]s, open PowerShell as administrator and run:
  reminal helper pair
Then type the code it shows into Full control in the Host menu on your device.
`

// FinishInstall runs the pairing that ends an install. The install itself
// has already succeeded, so a pairing refused only because this is not the
// computer's own console is not a failure: it says so and how to pair.
func FinishInstall(pair func() error, computer string, out io.Writer) error {
	err := pair()
	if errors.Is(err, ErrNotAtComputer) {
		fmt.Fprintf(out, installedNotPairedWords, computer)
		return nil
	}
	return err
}
