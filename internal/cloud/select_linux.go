//go:build linux

package cloud

import "syscall"

// selectReadable waits until at least one of the two descriptors is readable.
func selectReadable(a, b int) ([2]bool, error) {
	var want syscall.FdSet
	if a < 0 || b < 0 || a >= len(want.Bits)*64 || b >= len(want.Bits)*64 {
		return [2]bool{}, syscall.EINVAL
	}
	want.Bits[a/64] |= int64(1) << (uint(a) % 64)
	want.Bits[b/64] |= int64(1) << (uint(b) % 64)
	for {
		set := want
		if _, err := syscall.Select(max(a, b)+1, &set, nil, nil, nil); err != nil {
			if err == syscall.EINTR {
				continue
			}
			return [2]bool{}, err
		}
		return [2]bool{
			set.Bits[a/64]&(int64(1)<<(uint(a)%64)) != 0,
			set.Bits[b/64]&(int64(1)<<(uint(b)%64)) != 0,
		}, nil
	}
}
