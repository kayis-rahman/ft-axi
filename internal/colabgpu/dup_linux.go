package colabgpu

import "syscall"

// dupTo uses Dup3 because Linux on arm64 has no Dup2.
func dupTo(from, to int) error { return syscall.Dup3(from, to, 0) }
