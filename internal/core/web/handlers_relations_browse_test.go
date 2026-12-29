package web

import "testing"

func TestLayOutDerivatives_ColumnCentres(t *testing.T) {

	g := layOutDerivatives([]int64{1, 2, 3, 4}, map[int64][]int64{2: {1}, 3: {1}, 4: {1}}, nil)
	if g.Cols != 3 || g.Width != derivSpanX {
		t.Fatalf("cols/width = %d/%d, want 3/%d", g.Cols, g.Width, derivSpanX)
	}
	want := map[int64]int{2: derivSpanX / 6, 3: derivSpanX / 2, 4: 5 * derivSpanX / 6}
	for _, seg := range g.Bands[0] {
		if seg.From != 1 {
			t.Errorf("segment from %d, want the source", seg.From)
		}
		if seg.X1 != derivSpanX/2 {
			t.Errorf("edge %d-%d starts at %d, want the source centred over the row", seg.From, seg.To, seg.X1)
		}
		if seg.X2 != want[seg.To] {
			t.Errorf("edge %d-%d lands at %d, want %d", seg.From, seg.To, seg.X2, want[seg.To])
		}
	}
}
