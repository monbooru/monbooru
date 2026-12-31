package monloader

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/monbooru/monwire/loader"
)

// ErrNoRules is a monloader that serves no rules call: one released before
// v1.14.0.
var ErrNoRules = errors.New("monloader serves no tag rules")

// TagRulesFor answers in the order of names.
func (l *Link) TagRulesFor(ctx context.Context, names []loader.TagName) ([]loader.TagRules, error) {
	resp, err := l.client.Post(ctx, "/api/v1/rules", loader.TagRulesRequest{Names: names})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotFound {
		return nil, ErrNoRules
	}
	if resp.StatusCode != http.StatusOK {
		return nil, refused(resp)
	}
	var out loader.TagRulesBatch
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out.Results, err
}

// TaggerRules are the tagger rules of monloader's rule sets that are on, in
// their order, and your rules a group switched off there; ErrNoRules when it
// does not have the call.
func (l *Link) TaggerRules(ctx context.Context) (loader.TaggerRules, error) {
	var out loader.TaggerRules
	resp, err := l.client.Do(ctx, http.MethodGet, "/api/v1/rules/taggers", nil)
	if err != nil {
		return out, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotFound {
		return out, ErrNoRules
	}
	if resp.StatusCode != http.StatusOK {
		return out, refused(resp)
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}
