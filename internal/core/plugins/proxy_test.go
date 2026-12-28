package plugins

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestCallsToPluginsTakeNoProxyFromTheEnvironment(t *testing.T) {
	var p *Peers
	mount := p.MountProxy(httptest.NewRequest("GET", "/plugins/notes/", nil), "notes", &url.URL{}, "", "", "")
	for name, rt := range map[string]http.RoundTripper{"a stream": streamClient.Transport, "a page": mount.Transport} {
		if tr, ok := rt.(*http.Transport); !ok || tr.Proxy != nil {
			t.Errorf("%s takes a proxy", name)
		}
	}
}

func TestARelayRequestCarriesTheVersionUnderTheHostsName(t *testing.T) {
	r := RelayRequest{Payload: PayloadVersion, Version: "1.30.0", Gallery: "a<&>b", Slot: "batch-bar", Button: "send", ImageIDs: []int64{1, 2}, Form: map[string]any{"k": "v"}}
	got, err := json.Marshal(r)
	want := `{"payload":1,"` + Host().Name + `":"1.30.0","gallery":"a\u003c\u0026\u003eb","slot":"batch-bar","button":"send","image_ids":[1,2],"form":{"k":"v"}}`
	if err != nil || string(got) != want {
		t.Errorf("request = %s, %v\nwant %s", got, err, want)
	}
	var back RelayRequest
	if err := json.Unmarshal(got, &back); err != nil || back.Gallery != r.Gallery || len(back.ImageIDs) != 2 {
		t.Errorf("read back = %+v, %v", back, err)
	}
}
