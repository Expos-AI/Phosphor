//go:build !windows

// Package lowpriv starts helper programs without administrator rights. Off
// Windows nothing is elevated, so there is nothing to drop.
package lowpriv

import "os/exec"

// Apply makes cmd run without administrator rights.
func Apply(*exec.Cmd) error { return nil }
