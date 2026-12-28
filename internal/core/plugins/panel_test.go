package plugins

import (
	"fmt"
	"strings"
	"testing"
)

func panelOf(t *testing.T, blocks string) (*Panel, error) {
	t.Helper()
	p, err := readPanel([]byte(`{"blocks":[` + blocks + `]}`))
	if p == nil {
		t.Fatalf("%s: %v", blocks, err)
	}
	return p, err
}

func TestEveryBlockTypeReads(t *testing.T) {
	for kind, block := range map[string]string{
		"text":   `{"text":"hello"}`,
		"pair":   `{"pair":["Score",0.82]}`,
		"tags":   `{"tags":["character:hakurei_reimu"],"label":"Would add"}`,
		"images": `{"images":[1,2]}`,
		"link":   `{"link":"show them","search":"data:quality.score:<20"}`,
		"meter":  `{"meter":0.5,"label":"Score"}`,
		"table":  `{"table":{"head":["a","b"],"rows":[["x",1],["y",true]]}}`,
		"button": `{"button":"drop","mode":"relay","path":"/drop","confirm":"Drop it?"}`,
		"form":   `{"form":[{"key":"below","type":"int","label":"Below","value":1600}],"submit":"Save","path":"/save"}`,
		"notice": `{"notice":"late","level":"warn"}`,
	} {
		p, err := panelOf(t, block)
		if err != nil || len(p.Blocks) != 1 || p.Blocks[0].Kind != kind {
			t.Errorf("%s: %+v, %v", kind, p.Blocks, err)
		}
	}
	p, _ := panelOf(t, `{"pair":["Score",0.82]},{"table":{"rows":[["x",1]]}},{"form":[{"key":"below","type":"int","label":"Below","value":1600}],"submit":"Save","path":"/save"}`)
	if p.Blocks[0].Label != "Score" || p.Blocks[0].Text != "0.82" || p.Blocks[1].Rows[0][1] != "1" || p.Blocks[2].Fields[0].Default != int64(1600) {
		t.Errorf("blocks = %+v", p.Blocks)
	}
}

func TestABlockThatDoesNotReadIsLeftOutAlone(t *testing.T) {
	const kept = `{"text":"kept"}`
	path := func(p string) string { return fmt.Sprintf(`{"button":"go","mode":"open","path":%q}`, p) }
	for name, tc := range map[string]struct{ block, why string }{
		"dots":            {path("/../x"), "leaves the plugin's own pages"},
		"escaped dots":    {path("/%2e%2e/x"), "leaves the plugin's own pages"},
		"dots in slashes": {path("/x/%2F..%2Fy"), "leaves the plugin's own pages"},
		"all escaped":     {path("/x/%2f%2E%2e%2Fy"), "leaves the plugin's own pages"},
		"a backslash":     {path("/x%5C..%2Fy"), "leaves the plugin's own pages"},
		"dots in a query": {path("/x?u=..%2Fy"), "leaves the plugin's own pages"},
		"half an escape":  {path("/x%2"), "invalid URL escape"},
		"two slashes":     {path("//evil.example"), "leaves the plugin's own pages"},
		"another site":    {path("https://evil.example"), "must start with /"},
		"no path":         {`{"button":"go","mode":"relay"}`, "it needs a path"},
		"a mode unknown":  {`{"button":"go","mode":"run","path":"/x"}`, "neither relay nor open"},
		"no label":        {`{"button":"","mode":"relay","path":"/x"}`, "1-40 characters"},
		"half a pair":     {`{"pair":["Score"]}`, "a label and a value"},
		"a link nowhere":  {`{"link":"show them"}`, "the search it opens"},
		"nine columns":    {`{"table":{"rows":[[1,2,3,4,5,6,7,8,9]]}}`, "8 columns at most"},
		"ids as text":     {`{"images":["a"]}`, "images"},
		"a field unknown": {`{"form":[{"key":"a","type":"colour","label":"A"}],"submit":"Save","path":"/x"}`, `unknown type "colour"`},
		"a field twice":   {`{"form":[{"key":"a","type":"text","label":"A"},{"key":"a","type":"text","label":"A"}],"submit":"Save","path":"/x"}`, "is there twice"},
		"not an object":   {`"text"`, "not an object"},
	} {
		p, err := panelOf(t, tc.block+","+kept)
		if len(p.Blocks) != 1 || p.Blocks[0].Text != "kept" || err == nil || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: kept %+v, %v, want %q", name, p.Blocks, err, tc.why)
		}
	}
	if p, err := panelOf(t, `{"hologram":1},`+kept); err != nil || len(p.Blocks) != 1 {
		t.Errorf("an unknown type: %+v, %v, want it skipped in silence", p.Blocks, err)
	}
}

func TestAPanelIsHeldToItsLimits(t *testing.T) {
	many := strings.TrimSuffix(strings.Repeat(`{"text":"x"},`, 65), ",")
	if p, err := panelOf(t, many); len(p.Blocks) != 64 || err == nil {
		t.Errorf("%d blocks, %v", len(p.Blocks), err)
	}
	ids := strings.TrimSuffix(strings.Repeat("7,", 30), ",")
	rows := strings.TrimSuffix(strings.Repeat(`["x"],`, 120), ",")
	p, _ := panelOf(t, `{"images":[`+ids+`]},{"table":{"rows":[`+rows+`]}},{"text":"`+strings.Repeat("é", 5000)+`"},{"meter":7},{"meter":-1}`)
	if n := len(p.Blocks[0].Images); n != 24 {
		t.Errorf("%d images", n)
	}
	if n := len(p.Blocks[1].Rows); n != 100 {
		t.Errorf("%d rows", n)
	}
	if n := len([]rune(p.Blocks[2].Text)); n != maxText+3 {
		t.Errorf("a text of %d characters", n)
	}
	if p.Blocks[3].Meter != 1 || p.Blocks[4].Meter != 0 {
		t.Errorf("meters = %v, %v", p.Blocks[3].Meter, p.Blocks[4].Meter)
	}
	for wire, want := range map[string]int{"0": 0, "-3": 0, "1": 2, "2.5": 2, "30": 30, "900": 60} {
		p, err := readPanel([]byte(`{"refresh":` + wire + `}`))
		if err != nil || p.Refresh != want {
			t.Errorf("refresh %s = %+v, %v, want %d", wire, p, err, want)
		}
	}
	for _, bad := range []string{``, `[]`, `<h1>`, `{"blocks":{}}`} {
		if p, err := readPanel([]byte(bad)); p != nil || err == nil {
			t.Errorf("%q read as %+v", bad, p)
		}
	}
}
