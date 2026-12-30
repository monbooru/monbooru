//go:build darwin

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
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Birthtimespec.Sec == 0 && st.Birthtimespec.Nsec == 0 {
		return 0, 0, false
	}
	return st.Birthtimespec.Sec, int64(st.Birthtimespec.Nsec), true
}
