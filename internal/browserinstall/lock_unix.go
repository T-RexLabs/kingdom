//go:build darwin || linux

package browserinstall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// lockPoll is how often a waiting install tries the lock again.
const lockPoll = 100 * time.Millisecond

// lockRoot holds root's lock, across processes, until the returned function
// runs. It waits for another install only while ctx lives.
func lockRoot(ctx context.Context, root string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(root, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open browser install lock: %w", err)
	}
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = file.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			_ = file.Close()
			return nil, fmt.Errorf("lock browser install: %w", err)
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// inUseName is the lock file inside a version's folder. An open
// installation holds it shared; pruning needs it exclusive.
const inUseName = ".in-use"

// errInUse reports a version that an open installation uses.
var errInUse = errors.New("the browser version is in use")

// lockInUse locks a version's folder without waiting: shared to use it,
// exclusive to remove it. It returns errInUse when the lock is held the other
// way.
func lockInUse(dir string, exclusive bool) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dir, inUseName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	if err := unix.Flock(int(file.Fd()), how|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errInUse
		}
		return nil, err
	}
	return file, nil
}
