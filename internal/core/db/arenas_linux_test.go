//go:build cgo

package db

import (
	"bufio"
	"fmt"
	"os"
	"runtime"
	"sync"
	"testing"
)

func TestGlibcArenasStayFew(t *testing.T) {
	d := openTestDB(t)
	var ready, wg sync.WaitGroup
	ready.Add(24)
	for range 24 {
		wg.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready.Done()
			ready.Wait()
			for range 20 {
				if _, err := QueryStrings(d.Read, `SELECT value FROM json_each(json_array(1, 2, 3)) ORDER BY value DESC`); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if n := glibcArenas(t); n > 4 {
		t.Errorf("%d arenas after reads on 24 threads, want the limit of 2 kept", n)
	}
}

func glibcArenas(t *testing.T) int {
	t.Helper()
	const window = 64 << 20
	f, err := os.Open("/proc/self/maps")
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = f.Close() }()
	n, used := 0, uint64(0)
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var from, to uint64
		var perms string
		if _, err := fmt.Sscanf(sc.Text(), "%x-%x %s", &from, &to, &perms); err != nil {
			t.Fatal(err)
		}
		if perms == "---p" && from == used && to%window == 0 {
			n++
		}
		used = 0
		if perms == "rw-p" && from%window == 0 {
			used = to
		}
	}
	return n
}
