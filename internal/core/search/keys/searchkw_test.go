package keys

import "testing"

func TestTheKeywordTablesAgree(t *testing.T) {
	for _, bad := range Disagreements() {
		t.Error(bad)
	}
}
