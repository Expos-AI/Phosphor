//go:build !windows

// Package lowpriv starts helper programs without administrator rights. Off
// Windows nothing is elevated, so there is nothing to drop.
package lowpriv

import "os/exec"

// Apply makes cmd run without administrator rights.
func Apply(*exec.Cmd) error { return nil }

// AsUser runs f. Off Windows Phosphor has no rights to drop.
func AsUser(f func() error) error { return f() }

// UserCanChange reports whether a less privileged user could change path.
// Off Windows Phosphor runs with the user's own rights: false.
func UserCanChange(string) bool { return false }
