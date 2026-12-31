//go:build !linux

package samba

import (
	"fmt"
	"os"
)

// fileUID has no implementation outside Linux -- Sambly only ever
// deploys there. This exists purely so the package still compiles on a
// developer's own machine (e.g. Windows) while working on unrelated
// code; PrepareShareRoot's caller already treats this kind of
// error as a hard failure of the share save, which is correct here too
// (there is no sensible fallback).
func fileUID(info os.FileInfo) (int, error) {
	return 0, fmt.Errorf("samba: not supported on this platform")
}

func keepOwner(string, os.FileInfo) {}

const openNonblock = 0

func fileGID(info os.FileInfo) (int, error) {
	return 0, fmt.Errorf("samba: not supported on this platform")
}
