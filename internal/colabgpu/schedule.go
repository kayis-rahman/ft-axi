package colabgpu

import (
	"errors"
	"os"
	"strings"
)

// maxLost bounds what a failure that keeps coming back can spend: each lost
// connection has already rented a runtime.
const maxLost = 3

// NoGPU reports that Colab granted no runtime for now, which costs nothing to
// ask again.
func NoGPU(err error) bool { return reCapacity.MatchString(err.Error()) }

// Final reports whether err ends a scheduled wait for good. A full Colab never
// does. A lost connection does once it has happened maxLost times, counted in
// the file at lost.
func Final(err error, lost string) bool {
	switch {
	case NoGPU(err):
		return false
	case !errors.Is(err, errConnectionLost):
		return true
	}
	seen, _ := os.ReadFile(lost)
	seen = append(seen, "lost\n"...)
	if os.WriteFile(lost, seen, 0o600) != nil {
		return true
	}
	return strings.Count(string(seen), "\n") >= maxLost
}
