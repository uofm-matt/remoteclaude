//go:build !darwin

package main

import "os"

// diskPath is p: only macOS opens a folder under another spelling of its name.
func diskPath(_ *os.File, p string) string { return p }
