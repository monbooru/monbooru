package plugins

import (
	"net/http/httptest"
	"testing"

	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
)

func TestOfNamesOnlyAPluginsToken(t *testing.T) {
	for _, tc := range []struct {
		name string
		tok  *apitoken.Token
		want string
	}{
		{"no token", nil, ""},
		{"hand-made", &apitoken.Token{Name: "ci"}, ""},
		{"contract 1 pairing", &apitoken.Token{Name: "simple-edit (paired)", Paired: "simple-edit"}, "simple-edit"},
		{"managed contract 2", &apitoken.Token{Paired: "quality", Class: apitoken.ClassPlugin}, "quality"},
		{"self-managed contract 2", &apitoken.Token{Paired: "upscale", Class: apitoken.ClassPluginPaired}, "upscale"},
		{"monloader", &apitoken.Token{Paired: contract.AppMonloader}, ""},
		{"worker", &apitoken.Token{Paired: peer.WorkerKey("gpu")}, ""},
		{"another feature's", &apitoken.Token{Paired: "x", Class: "booru"}, ""},
	} {
		r := httptest.NewRequest("GET", "/api/v1/tags", nil)
		if tc.tok != nil {
			r = WithToken(r, tc.tok)
		}
		if got := Of(r); got != tc.want {
			t.Errorf("%s: Of = %q, want %q", tc.name, got, tc.want)
		}
	}
}
