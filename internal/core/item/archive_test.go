package item

import "testing"

func TestNaturalLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"page1.doc", "page2.doc", true},
		{"page2.doc", "page10.doc", true},
		{"page10.doc", "page2.doc", false},
		{"page001.doc", "page2.doc", true},
		{"a.doc", "b.doc", true},
		{"chapter1/01.doc", "chapter1/10.doc", true},
		{"chapter1/10.doc", "chapter2/01.doc", true},
		{"ch1/p01.doc", "ch01/p1.doc", true},
		{"ch01/p1.doc", "ch1/p01.doc", false},
	}
	for _, c := range cases {
		if got := NaturalLess(c.a, c.b); got != c.want {
			t.Errorf("NaturalLess(%q,%q)=%v want %v", c.a, c.b, got, c.want)
		}
	}
}
