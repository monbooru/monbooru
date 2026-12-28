package plugins

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
)

// An Action is what a button a plugin put in a panel does. The browser holds
// it sealed, and can neither write one nor move it to another plugin or slot.
type Action struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	// Fields are a form's, as the JSON of a plugin.Settings.
	Fields json.RawMessage `json:"fields,omitempty"`
}

func (p *Peers) Seal(name, slotID string, a Action) string {
	data, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(append(p.sign(name, slotID, data), data...))
}

func (p *Peers) Unseal(name, slotID, handle string) (Action, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(handle)
	if err != nil || len(raw) < sha256.Size {
		return Action{}, false
	}
	sum, data := raw[:sha256.Size], raw[sha256.Size:]
	var a Action
	if !hmac.Equal(sum, p.sign(name, slotID, data)) || json.Unmarshal(data, &a) != nil {
		return Action{}, false
	}
	return a, true
}

// A plugin's name and a slot id hold no newline, so no two of them sign alike.
func (p *Peers) sign(name, slotID string, data []byte) []byte {
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(name + "\n" + slotID + "\n"))
	mac.Write(data)
	return mac.Sum(nil)
}
