//go:build !windows && !darwin && !linux

package files

func birthTime(string) (int64, int64, bool) { return 0, 0, false }
