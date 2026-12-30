//go:build windows

package files

import (
	"os"
	"syscall"
)

func birthTime(path string) (int64, int64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return 0, 0, false
	}
	ticks := uint64(data.CreationTime.HighDateTime)<<32 | uint64(data.CreationTime.LowDateTime)
	if ticks == 0 {
		return 0, 0, false
	}
	const unixEpochInFiletime = 11644473600
	sec := int64(ticks/10_000_000) - unixEpochInFiletime
	nsec := int64(ticks%10_000_000) * 100
	return sec, nsec, true
}
