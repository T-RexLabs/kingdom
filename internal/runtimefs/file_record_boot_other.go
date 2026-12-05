//go:build !darwin && !linux

package runtimefs

// currentBoot reports that no file record is kept here. Windows lets programs
// set a file's change time, which the record relies on.
func currentBoot() (string, bool) { return "", false }
