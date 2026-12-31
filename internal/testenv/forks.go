package testenv

import "syscall"

// Unforked runs write, which writes a program that a test starts afterwards.
// No process is forked meanwhile: a child of a test beside this one would hold
// the file open for writing until it runs its own program, and Linux refuses to
// start a file that is open for writing ("text file busy"). To wait for such
// children after the write is not enough, because Linux wakes the parent a
// moment before the child has closed its files.
func Unforked(write func()) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	write()
}
