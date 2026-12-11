//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package cli

const termiosSize = 256

const ioctlGetTermios = 0x40487413
