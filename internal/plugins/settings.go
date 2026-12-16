package plugins

import (
	"context"
	"net/http"
	"time"

	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// SettingsTimeout bounds the call that hands a plugin its settings.
const SettingsTimeout = 5 * time.Second

// Values are the settings a plugin works with: what was saved, else the
// manifest's default, else the type's empty value, null for an int.
func Values(m plugin.Manifest, saved map[string]any) map[string]any {
	out := make(map[string]any, len(m.Settings))
	for _, s := range m.Settings {
		out[s.Key] = emptySetting(s)
		if s.Default != nil {
			out[s.Key] = s.Default
		}
		if v, ok := saved[s.Key]; ok {
			if v, err := s.Value(v); err == nil {
				out[s.Key] = v
			}
		}
	}
	return out
}

func emptySetting(s plugin.Setting) any {
	switch s.Type {
	case plugin.TypeInt:
		return nil
	case plugin.TypeBool:
		return false
	case plugin.TypeTags:
		return []string{}
	}
	return ""
}

// KeptSettings is saved without what the manifest no longer has or no longer
// takes, so that a setting that comes back starts from its default.
func KeptSettings(m plugin.Manifest, saved map[string]any) map[string]any {
	out := map[string]any{}
	for key, v := range saved {
		if s, ok := m.Settings.Find(key); ok {
			if v, err := s.Value(v); err == nil {
				out[key] = v
			}
		}
	}
	return out
}

func CallSettings(ctx context.Context, name, base, token string, values map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, SettingsTimeout)
	defer cancel()
	resp, err := call(ctx, name, http.MethodPost, base+"/settings", token, map[string]any{"values": values})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}
