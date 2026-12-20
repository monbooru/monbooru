package tagger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/worker"
)

const dispatchSchemaVersion = 1

type dispatchDoc struct {
	Version int              `json:"version"`
	Rules   []worker.Mapping `json:"rules"`
}

func DispatchTargetCategories(dataPath, taggerName string) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range slices.Concat(allDispatchRules(dataPath, taggerName), setLayer(setMappings(taggerName))) {
		if e.Category == "" || seen[e.Category] {
			continue
		}
		seen[e.Category] = true
		out = append(out, e.Category)
	}
	return out
}

// Overlay rules come last, so a map keyed on Source keeps them.
func allDispatchRules(dataPath, taggerName string) []worker.Mapping {
	return slices.Concat(DefaultDispatchRules(taggerName), OverlayDispatchRules(dataPath, taggerName))
}

// DefaultDispatchRules are a tagger's dispatch_default.json, as its worker
// sends them.
func DefaultDispatchRules(taggerName string) []worker.Mapping {
	h, ok := CurrentPool().heldModel(taggerName)
	if !ok {
		return nil
	}
	return h.labels.Mappings
}

// OverlayPath is where a tagger's mappings live: in the data folder, since
// they are about this library's tags, not about the model.
func OverlayPath(dataPath, taggerName string) string {
	return filepath.Join(dataPath, taggerName+".dispatch.json")
}

func OverlayDispatchRules(dataPath, taggerName string) []worker.Mapping {
	rules, err := ReadDispatchOverlay(dataPath, taggerName)
	if err != nil {
		logx.Warnf("tagger: %s: %v", OverlayPath(dataPath, taggerName), err)
		return nil
	}
	return rules
}

// ReadDispatchOverlay is the strict read for edits: a missing file is no
// rules, any other failure is an error.
func ReadDispatchOverlay(dataPath, taggerName string) ([]worker.Mapping, error) {
	data, err := os.ReadFile(OverlayPath(dataPath, taggerName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeDispatchDoc(data)
}

func decodeDispatchDoc(data []byte) ([]worker.Mapping, error) {
	var doc dispatchDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse failed: %w", err)
	}
	if doc.Version != dispatchSchemaVersion {
		return nil, fmt.Errorf("schema version %d unsupported (want %d)", doc.Version, dispatchSchemaVersion)
	}
	return doc.Rules, nil
}
