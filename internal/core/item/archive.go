package item

import "strings"

// NaturalLess does not fold case; callers lowercase both sides.
func NaturalLess(a, b string) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		ai, aj := a[i], b[j]
		ad := ai >= '0' && ai <= '9'
		bd := aj >= '0' && aj <= '9'
		if ad && bd {
			as, bs := i, j
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			as2 := as
			for as2 < i && a[as2] == '0' {
				as2++
			}
			bs2 := bs
			for bs2 < j && b[bs2] == '0' {
				bs2++
			}
			la, lb := i-as2, j-bs2
			if la != lb {
				return la < lb
			}
			if cmp := strings.Compare(a[as2:i], b[bs2:j]); cmp != 0 {
				return cmp < 0
			}
			if i-as != j-bs {
				return i-as < j-bs
			}
			continue
		}
		if ai != aj {
			return ai < aj
		}
		i++
		j++
	}
	return len(a) < len(b)
}
