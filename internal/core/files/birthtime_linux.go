//go:build linux

package files

import (
	"golang.org/x/sys/unix"
)

func birthTime(path string) (int64, int64, bool) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_BTIME, &st); err != nil ||
		st.Mask&unix.STATX_BTIME == 0 {
		return 0, 0, false
	}
	if st.Btime.Sec == 0 && st.Btime.Nsec == 0 {
		return 0, 0, false
	}
	return st.Btime.Sec, int64(st.Btime.Nsec), true
}
