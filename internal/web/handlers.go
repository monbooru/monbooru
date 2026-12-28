package web

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/db"
	meta "github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/models"
)

func (s *Server) notFoundData(r *http.Request) any {
	return s.Base(r, "", "Not found - "+s.AppName())
}

func loadSDMeta(ctx context.Context, database *db.DB, id int64) *models.SDMetadata {
	var m models.SDMetadata
	err := database.Read.QueryRowContext(ctx,
		`SELECT image_id, COALESCE(prompt, ''), COALESCE(negative_prompt, ''), COALESCE(model, ''), seed,
		        COALESCE(sampler, ''), steps, cfg_scale, COALESCE(raw_params, ''), COALESCE(generation_hash, '')
		 FROM sd_metadata WHERE image_id = ?`, id,
	).Scan(&m.ImageID, &m.Prompt, &m.NegativePrompt, &m.Model, &m.Seed, &m.Sampler, &m.Steps, &m.CFGScale, &m.RawParams, &m.GenerationHash)
	if err != nil {
		return nil
	}
	if m.RawParams != "" {
		m.ParsedParams = meta.ParseAllSDParams(m.RawParams)
	}
	return &m
}

func loadComfyMeta(ctx context.Context, database *db.DB, id int64) *models.ComfyUIMetadata {
	var m models.ComfyUIMetadata
	err := database.Read.QueryRowContext(ctx,
		`SELECT image_id, COALESCE(prompt, ''), COALESCE(model_checkpoint, ''), seed, COALESCE(sampler, ''),
		        steps, cfg_scale, COALESCE(raw_workflow, ''), COALESCE(generation_hash, '')
		 FROM comfyui_metadata WHERE image_id = ?`, id,
	).Scan(&m.ImageID, &m.Prompt, &m.ModelCheckpoint, &m.Seed, &m.Sampler, &m.Steps, &m.CFGScale, &m.RawWorkflow, &m.GenerationHash)
	if err != nil {
		return nil
	}
	return &m
}

// Must match the stylesheet's --bg.
const defaultThemeColor = "#0e0e0e"

func (s *Server) manifestHandler(w http.ResponseWriter, r *http.Request) {
	icon := map[string]any{
		"src":     "/static/icon-192.png",
		"sizes":   "192x192",
		"type":    "image/png",
		"purpose": "any maskable",
	}
	name := s.AppName()
	color := cmp.Or(s.themeColor(), defaultThemeColor)
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	// Built from live config, so a cached copy would keep the old name
	// after a rename.
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":             name,
		"short_name":       name,
		"id":               "/",
		"start_url":        "/",
		"display":          "standalone",
		"background_color": color,
		"theme_color":      color,
		"icons":            []map[string]any{icon},
	})
}
