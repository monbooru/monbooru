package web

import (
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/app/shell"
)

func pathTaggerName(w http.ResponseWriter, r *http.Request) (string, bool) {
	v := strings.TrimSpace(r.PathValue("name"))
	if err := tagger.ValidateTaggerName(v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	return v, true
}

func taggerNameAndForm(w http.ResponseWriter, r *http.Request) (string, bool) {
	name, ok := pathTaggerName(w, r)
	if !ok {
		return "", false
	}
	if !shell.ParseFormOK(w, r) {
		return "", false
	}
	return name, true
}
