package plugins

import (
	"net/http"

	"github.com/monbooru/moncore/apitoken"
)

// Of names the plugin whose token authorized the request, or "".
func Of(r *http.Request) string {
	if t := apitoken.Of(r); t != nil && isPlugin(*t) {
		return t.Paired
	}
	return ""
}

// Contract2 tells a token the app minted for a contract-2 plugin.
func Contract2(t *apitoken.Token) bool {
	return t != nil && (t.Class == apitoken.ClassPlugin || t.Class == apitoken.ClassPluginPaired)
}

func isPlugin(t apitoken.Token) bool {
	if Contract2(&t) {
		return true
	}
	return t.Class == "" && !wired().Companion(t.Paired)
}

// EventSource is the name the event log gives the writes made with t.
func EventSource(t *apitoken.Token) string {
	switch {
	case t == nil:
		return ""
	case Contract2(t):
		return Source(t.Paired)
	case t.Paired != "":
		return t.Paired
	}
	return "token:" + t.Name
}
