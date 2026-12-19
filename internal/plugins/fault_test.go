package plugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOnlyAConnectionThatIsRefusedIsARefusal(t *testing.T) {
	let := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-let }))
	defer slow.Close()
	defer close(let)
	drops := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer drops.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, tc := range map[string]struct {
		target string
		want   bool
	}{
		"slow": {slow.URL, false}, "drops the call": {drops.URL, false}, "closed": {closed.URL, true},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, err := CallRelay(ctx, "quality", tc.target, "sek", RelayRequest{})
		cancel()
		if err == nil || Refused(err) != tc.want {
			t.Errorf("%s: Refused(%v) = %v, want %v", name, err, !tc.want, tc.want)
		}
	}
}
