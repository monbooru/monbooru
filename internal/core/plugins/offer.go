package plugins

import (
	"encoding/json"
	"slices"

	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/plugin"
)

// OfferPart is what a plugin's pairing offer says beyond the words of a
// pairing.
type OfferPart struct {
	Buttons  []plugin.Button `json:"buttons"`
	Contract int             `json:"contract"`
	Manifest json.RawMessage `json:"manifest"`
}

// OfferKept is what is kept of a plugin's offer until its pairing.
type OfferKept struct {
	Buttons []plugin.Button
	// Manifest is what a contract 2 plugin that runs on its own asks for, as
	// its JSON; its scopes are the manifest's.
	Manifest string
	// Warnings are the parts of the manifest left out.
	Warnings []string
}

// KeptOf is what o keeps of a plugin's offer, nothing for another peer's.
func KeptOf(o link.Offer) OfferKept {
	x, _ := o.Extra.(OfferKept)
	return x
}

// OpenOutranksScopes says an open button's page, which runs on the app's
// origin with the user's session, grants more than the offer's scopes:
// they lack write.
func OpenOutranksScopes(o link.Offer) bool {
	return !slices.Contains(o.Scopes, monwire.ScopeWrite) &&
		slices.ContainsFunc(KeptOf(o).Buttons, func(b plugin.Button) bool { return b.Mode == plugin.ModeOpen })
}
