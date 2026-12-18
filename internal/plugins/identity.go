package plugins

import (
	"context"
	"net/http"

	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
)

type tokenKey struct{}

func WithToken(r *http.Request, t *apitoken.Token) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), tokenKey{}, t))
}

// TokenOf is the token that authorized an API request, or nil.
func TokenOf(r *http.Request) *apitoken.Token {
	t, _ := r.Context().Value(tokenKey{}).(*apitoken.Token)
	return t
}

// Of names the plugin whose token authorized the request, or "".
func Of(r *http.Request) string {
	if t := TokenOf(r); t != nil && isPlugin(*t) {
		return t.Paired
	}
	return ""
}

// Contract2 tells a token monbooru minted for a contract-2 plugin.
func Contract2(t *apitoken.Token) bool {
	return t != nil && (t.Class == apitoken.ClassPlugin || t.Class == apitoken.ClassPluginPaired)
}

func isPlugin(t apitoken.Token) bool {
	if Contract2(&t) {
		return true
	}
	_, worker := peer.WorkerLabel(t.Paired)
	return t.Class == "" && t.Paired != contract.AppMonloader && !worker
}

// EventSource is the name the event log gives the writes made with t.
func EventSource(t *apitoken.Token) string {
	switch {
	case t == nil:
		return ""
	case Contract2(t):
		return TagSource(t.Paired)
	case t.Paired != "":
		return t.Paired
	}
	return "token:" + t.Name
}

// TagSource is the source a contract-2 plugin's tags go under.
func TagSource(name string) string { return "plugin:" + name }
