//go:build !linux && !darwin

package run

import "io/fs"

func identity(fs.FileInfo) string { return "" }
