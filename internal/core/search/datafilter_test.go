package search

import (
	"strings"
	"testing"
)

func TestDataSort_OnlyReadsAReference(t *testing.T) {
	for sort, want := range map[string]string{"data:p.k": "p/k", "data:Simple-Edit.a_1": "Simple-Edit/a_1", "data:": "/", "data:p": "/", "data:p.": "/", "data:p.k'": "/", "newest": "/"} {
		plugin, key, ok := DataSort(sort)
		if !ok {
			plugin, key = "", ""
		}
		if got := strings.Join([]string{plugin, key}, "/"); got != want {
			t.Errorf("DataSort(%q) = %s, want %s", sort, got, want)
		}
	}
}
