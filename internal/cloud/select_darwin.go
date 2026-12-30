//go:build darwin

package cloud

import "syscall"

// selectReadable waits until at least one of the two descriptors is readable.
func selectReadable(a, b int) ([2]bool, error) {
	var want syscall.FdSet
	if a < 0 || b < 0 || a >= len(want.Bits)*32 || b >= len(want.Bits)*32 {
		return [2]bool{}, syscall.EINVAL
	}
	want.Bits[a/32] |= int32(1) << (uint(a) % 32)
	want.Bits[b/32] |= int32(1) << (uint(b) % 32)
	for {
		set := want
		if err := syscall.Select(max(a, b)+1, &set, nil, nil, nil); err != nil {
			if err == syscall.EINTR {
				continue
			}
			return [2]bool{}, err
		}
		return [2]bool{
			set.Bits[a/32]&(int32(1)<<(uint(a)%32)) != 0,
			set.Bits[b/32]&(int32(1)<<(uint(b)%32)) != 0,
		}, nil
	}
}
