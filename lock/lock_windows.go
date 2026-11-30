package lock

import (
	"errors"
	"syscall"
)

const sharingViolation = syscall.Errno(32)

// acquire opens the file without sharing it, which Windows enforces.
func acquire(path string) (func(), error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, sharingViolation) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { syscall.CloseHandle(h) }, nil
}
