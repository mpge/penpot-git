// Package lock lets only one process use a folder at a time.
package lock

import (
	"errors"
	"os"
	"path/filepath"
)

// ErrBusy means another process holds the lock.
var ErrBusy = errors.New("another run is using this data folder")

// Acquire locks dir and returns a function that unlocks it. The system also
// unlocks it when the process ends.
func Acquire(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return acquire(filepath.Join(dir, ".lock"))
}
