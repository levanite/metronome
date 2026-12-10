//go:build !unix

package store

import "os"

// tryLock is a no-op on platforms without flock; a single instance is assumed.
func tryLock(*os.File) (bool, error) { return true, nil }

func unlockFile(*os.File) {}
