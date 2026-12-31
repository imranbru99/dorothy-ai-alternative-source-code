//go:build !linux && !darwin

package hold

import "errors"

var errSystem = errors.New("the runner works on Linux and macOS; the control room itself runs here")

// Begin is not available on this system.
func Begin(string, Spec, []string) error { return errSystem }

// Alive is not available on this system.
func Alive(string) bool { return false }

// Tell is not available on this system.
func Tell(string, Message) error { return errSystem }

// Keep is not available on this system.
func Keep(string) error { return errSystem }

// Sweep is not available on this system.
func Sweep(string) {}
