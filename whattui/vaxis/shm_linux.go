//go:build linux

package vaxis

import (
	"os"
	"strconv"
	"sync/atomic"
)

// shmDir is where POSIX shared memory objects live on linux, so a plain
// file write is a shm_open away from what the terminal will see.
const shmDir = "/dev/shm/"

var shmSeq atomic.Uint64

// newShmObject writes b to a fresh POSIX shared memory object and returns
// the name to hand the terminal. The terminal unlinks the object once it
// has read it, so every call needs a name of its own.
func newShmObject(b []byte) (string, error) {
	name := "/vaxis-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatUint(shmSeq.Add(1), 36)
	f, err := os.OpenFile(shmDir+name[1:], os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(shmDir + name[1:])
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(shmDir + name[1:])
		return "", err
	}
	return name, nil
}

// unlinkShmObject drops an object the terminal never claimed.
func unlinkShmObject(name string) {
	if name == "" {
		return
	}
	os.Remove(shmDir + name[1:])
}
