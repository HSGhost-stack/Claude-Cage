package main

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// Match the spelling Getwd used after entering the environment, since that
// spelling is part of the VM identity. Windows keeps the entered path. On
// Unix Getwd prefers a matching absolute PWD, then the physical directory.
func runEnvironmentDir(directory string) (string, error) {
	if runtime.GOOS != "windows" {
		if pwd := os.Getenv("PWD"); filepath.IsAbs(pwd) {
			a, ea := os.Stat(pwd)
			b, eb := os.Stat(directory)
			if ea == nil && eb == nil && os.SameFile(a, b) {
				return vmname.AbsDir(pwd)
			}
		}
		physical, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return "", err
		}
		directory = physical
	}
	return vmname.AbsDir(directory)
}
