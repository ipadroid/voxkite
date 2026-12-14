//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package model

import "os"

func storeOpenFileNoFollow(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
