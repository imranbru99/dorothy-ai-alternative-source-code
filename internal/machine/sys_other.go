//go:build !linux && !darwin

package machine

import "errors"

func lock(string) (func(), error) {
	return nil, errors.New("the runner works on Linux and macOS")
}

func space(string) uint64 { return 1 << 62 }
