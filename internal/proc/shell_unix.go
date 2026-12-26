//go:build !windows

package proc

import "os"

func findShell() (string, error) {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell, nil
	}
	return "/bin/sh", nil
}

func posixShellFlags() []string {
	return []string{"-lc"}
}
