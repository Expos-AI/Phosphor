//go:build !windows

// Package secdir is the folder for files the elevated process runs or
// trusts. Off Windows (the development harness) nothing is elevated, so it
// is an ordinary per-user folder.
package secdir

import (
	"os"
	"path/filepath"
)

// Dir returns the folder, creating it on first use.
func Dir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	p := filepath.Join(base, "phosphor", "protected")
	return p, os.MkdirAll(p, 0o700)
}

// Sub returns (and creates) a folder inside Dir.
func Sub(name ...string) (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(append([]string{d}, name...)...)
	return p, os.MkdirAll(p, 0o700)
}

// Trusted reports whether a file may be loaded or run.
func Trusted(string) bool { return true }

// System returns a system program's path.
func System(name ...string) string { return filepath.Join(name...) }

// CleanEnv returns the environment for child processes.
func CleanEnv() []string { return os.Environ() }
