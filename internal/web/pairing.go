package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/pairing"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/shared/session"
	"github.com/monbooru/monbooru/internal/tagger"
)

// The pairing routes sit outside the api auth wrapper, since the operator's
// approval is the gate, so they apply its CORS policy themselves.
func (s *Server) pairCORS(w http.ResponseWriter, r *http.Request) bool {
	return api.CORSOK(w, r, s.cfgSnapshot())
}

func pairRefuse(w http.ResponseWriter, f *pairing.Refusal) {
	contract.WriteJSON(w, f.Status, contract.Error{Error: f.Msg, Code: f.Code})
}

func (s *Server) pairedWith(app string) bool {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Auth.Tokens.Paired(app) != nil
}

func (s *Server) pairRequest(w http.ResponseWriter, r *http.Request) {
	if !s.pairCORS(w, r) {
		return
	}
	var body struct {
		pairing.RequestBody
		Buttons  []config.PluginButton `json:"buttons"`
		Contract int                   `json:"contract"`
		Manifest json.RawMessage       `json:"manifest"`
	}
	if f := pairing.DecodeOffer(w, r, &body); f != nil {
		pairRefuse(w, f)
		return
	}
	if string(body.Manifest) == "null" || companionApp(body.App) {
		body.Manifest = nil
	}
	if body.Manifest != nil {
		body.Buttons = nil
	}
	if err := peer.ValidateOffer(body.App, body.Version, body.Buttons); err != nil {
		pairRefuse(w, &pairing.Refusal{Status: http.StatusBadRequest, Code: pairing.CodeInvalidRequest, Msg: err.Error()})
		return
	}
	if body.Contract > plugins.Contract {
		msg := fmt.Sprintf("%s speaks plugin contract %d, this monbooru speaks %d", body.App, body.Contract, plugins.Contract)
		logx.Warnf("pairing: refused: %s", msg)
		contract.WriteJSON(w, http.StatusConflict, contract.Error{Error: msg, Code: "contract_unsupported"})
		return
	}
	// A re-pair is not a conflict: a replaced plugin comes back with no
	// credentials. It still queues for approval.
	req := peer.Req{
		Request:   pairing.Request{App: body.App, Label: body.Label, Source: session.ClientIP(r), Scopes: peer.GrantedScopes(body.RequestedScopes)},
		URL:       body.URL,
		PeerToken: body.PeerToken, Version: body.Version, Buttons: body.Buttons,
	}
	if !companionApp(body.App) {
		if f := s.offeredManifest(&req, body.Contract, body.Manifest); f != nil {
			logx.Infof("pairing: refused %s from %s: %s", body.App, req.Source, f.Msg)
			pairRefuse(w, f)
			return
		}
		if err := s.caseTwin(body.App); err != nil {
			logx.Infof("pairing: refused %s from %s: %v", body.App, req.Source, err)
			pairRefuse(w, &pairing.Refusal{Status: http.StatusConflict, Code: "name_taken", Msg: body.App + ": " + err.Error()})
			return
		}
	}
	if body.App == contract.AppMonworker {
		if req.WorkerName() == tagger.LocalWorker {
			pairRefuse(w, &pairing.Refusal{Status: http.StatusBadRequest, Code: pairing.CodeInvalidRequest, Msg: "the name local is the local worker's; set MONWORKER_NAME"})
			return
		}
		req.Scopes, req.Buttons = nil, nil
		// Two machines under one name would take each other's place.
		var msg string
		if s.addedByAddress(req.WorkerName()) {
			msg = listedByAddress(req.WorkerName())
		} else if s.pairedWith(req.Paired()) {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			at, answers := s.pool.Answers(ctx, req.WorkerName())
			cancel()
			if answers {
				msg = fmt.Sprintf("a worker named %s is already paired and answers at %s; set MONWORKER_NAME to another name", req.WorkerName(), at)
			}
		}
		if msg != "" {
			logx.Infof("pairing: refused %s from %s: %s", req.Paired(), session.ClientIP(r), msg)
			pairRefuse(w, &pairing.Refusal{Status: http.StatusConflict, Code: "name_taken", Msg: msg})
			return
		}
	}
	req.Repair = s.pairedWith(req.Paired())
	req.PrivateSource = privateSource(r)
	req.Auto = s.autoApproves(r, req)
	accepted, f := s.pairs.Offer(req)
	if f != nil {
		pairRefuse(w, f)
		return
	}
	logx.Infof("pairing: request from %s (%s)", req.Paired(), body.URL)
	if req.Auto {
		s.pairs.SetState(accepted.RequestID, pairing.Approved)
		logx.Infof("pairing: approved request %s from %s without a click", accepted.RequestID, req.Source)
	}
	contract.WriteJSON(w, http.StatusOK, accepted)
}

// readManifest takes the manifest as an object, or as the text of a
// plugin.toml.
func readManifest(sent json.RawMessage) (plugin.Manifest, plugin.Report) {
	var text string
	if json.Unmarshal(sent, &text) != nil {
		return plugin.ParseJSON(sent)
	}
	m, report := plugin.Parse([]byte(text))
	if m.Contract < 2 && report.Err() == nil {
		report.Refused = append(report.Refused, "a manifest is sent with contract 2")
	}
	return m, report
}

// offeredManifest reads what a contract 2 offer asks for into req. A plugin
// monbooru runs pairs through its folder alone: an offer under its name could
// otherwise take its place, the name being the offer's own claim.
func (s *Server) offeredManifest(req *peer.Req, contract int, sent json.RawMessage) *pairing.Refusal {
	offers2 := contract >= 2 || sent != nil
	for _, e := range s.effectivePlugins() {
		if strings.EqualFold(e.Name, req.App) && (e.Folder >= 2 || e.Folder == 1 && offers2) {
			return &pairing.Refusal{Status: http.StatusConflict, Code: "managed_plugin",
				Msg: fmt.Sprintf("monbooru runs %s from its plugins folder, with contract %d: Enable gives it its token", e.Name, e.Folder)}
		}
	}
	if !offers2 {
		return nil
	}
	refuse := func(msg string) *pairing.Refusal {
		return &pairing.Refusal{Status: http.StatusBadRequest, Code: pairing.CodeInvalidRequest, Msg: msg}
	}
	if sent == nil {
		return refuse("a contract 2 offer carries its manifest")
	}
	if reason, refused := plugins.ReserveName(req.App); refused {
		return refuse(reason)
	}
	m, report := readManifest(sent)
	if err := report.Err(); err != nil {
		return refuse(err.Error())
	}
	for _, w := range report.Warnings {
		logx.Warnf("pairing: %s: %s", req.App, w)
	}
	approved, err := json.Marshal(m)
	if err != nil {
		return refuse(err.Error())
	}
	req.Manifest, req.Warnings, req.Buttons = string(approved), report.Warnings, nil
	req.Scopes = plugins.Scopes(m)
	req.Version = cmp.Or(req.Version, m.Version)
	return nil
}

func (s *Server) caseTwin(name string) error {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return plugins.CaseTwin(s.cfg, name)
}

func (s *Server) pairStatus(w http.ResponseWriter, r *http.Request) {
	if !s.pairCORS(w, r) {
		return
	}
	body, f := s.pairs.Poll(r.URL.Query().Get("id"), s.mintPairedToken)
	if f != nil {
		pairRefuse(w, f)
		return
	}
	if body.Token != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	contract.WriteJSON(w, http.StatusOK, body)
}

// Removes only locally: calling the peer back would loop.
func (s *Server) pairTeardown(w http.ResponseWriter, r *http.Request) {
	if !s.pairCORS(w, r) {
		return
	}
	paired, _ := s.pairedBy(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if paired == "" {
		pairRefuse(w, pairing.NoPairingToken())
		return
	}
	if err := s.removePairing(paired); err != nil {
		pairRefuse(w, &pairing.Refusal{Status: http.StatusInternalServerError, Code: pairing.CodeRemoveFailed, Msg: err.Error()})
		return
	}
	logx.Infof("pairing: %s removed the pairing remotely", paired)
	contract.WriteJSON(w, http.StatusOK, pairing.StatusBody{Status: pairing.Removed})
}

// A worker never calls monbooru but to pair, so at start it asks whether
// its pairing still holds: a 401 tells it to offer again.
func (s *Server) pairCheck(w http.ResponseWriter, r *http.Request) {
	if !s.pairCORS(w, r) {
		return
	}
	s.endUnapproved()
	secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if paired, _ := s.pairedBy(secret); paired == "" {
		pairRefuse(w, pairing.NoPairingToken())
		return
	}
	// It also says where it listens now: a new port, or a new host.
	var body pairing.RequestBody
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	if u, err := url.Parse(body.URL); err != nil || u.Host == "" {
		body.URL = ""
	}
	s.repointPeer(secret, body.URL, session.ClientIP(r))
	contract.WriteJSON(w, http.StatusOK, pairing.StatusBody{Status: pairing.Approved})
}

// Any call carrying a peer's own token names where it is now, so a
// recreated container's new IP is followed without a re-pair.
func (s *Server) notePeerAddress(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			s.repointPeer(secret, "", session.ClientIP(r))
		}
		next(w, r)
	}
}

// repointPeer moves the peer holding secret to advertised, else to the
// address it has, on the host it called from.
func (s *Server) repointPeer(secret, advertised, source string) {
	app, was := s.pairedBy(secret)
	moved := peer.CallbackURL(cmp.Or(advertised, was), source)
	if app == "" || moved == was {
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
		peer.Repoint(c, app, moved)
		return nil
	}); err == nil {
		logx.Infof("pairing: %s moved to %s", app, moved)
	}
}

// A token monbooru gave a plugin it runs is no pairing: nothing is removed
// or moved with it but by its own hello.
func (s *Server) pairedBy(secret string) (app, peerURL string) {
	if secret == "" {
		return "", ""
	}
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if tok := s.cfg.Auth.Tokens.ByHash(apitoken.Hash(secret)); tok != nil && tok.Class != apitoken.ClassPlugin {
		return tok.Paired, tok.PeerURL
	}
	return "", ""
}

func (s *Server) addedByAddress(name string) bool {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return peer.AddedByAddress(s.cfg, name)
}

func listedByAddress(name string) string {
	return fmt.Sprintf("a worker named %s is already listed, added by address; set MONWORKER_NAME to another name", name)
}

func (s *Server) mintPairedToken(req peer.Req) (string, error) {
	name, scopes := req.App+" (paired)", peer.GrantedScopes(req.Scopes)
	if req.App == contract.AppMonworker {
		name, scopes = req.WorkerName()+" (worker)", []string{}
	}
	if req.Manifest != "" {
		scopes = req.Scopes
	}
	tok, secret := apitoken.New(name, scopes)
	tok.Paired = req.Paired()
	if req.Manifest != "" {
		tok.Class = apitoken.ClassPluginPaired
	}
	tok.PeerURL = req.Address()
	folder := false
	if !companionApp(req.App) {
		e, _ := s.effective(req.App)
		folder = e.Dir != ""
	}
	var refused bool
	if err := s.withConfig(func(c *config.Config) error {
		if req.App == contract.AppMonworker && peer.AddedByAddress(c, req.WorkerName()) {
			refused = true
			return errors.New(listedByAddress(req.WorkerName()))
		}
		// Its folder came after the offer.
		if t := c.Auth.Tokens.Paired(req.App); t != nil && t.Class == apitoken.ClassPlugin {
			refused = true
			return errors.New("monbooru runs " + req.App + " itself")
		}
		if !companionApp(req.App) {
			if err := plugins.CaseTwin(c, req.App); err != nil {
				refused = true
				return err
			}
		}
		var before plugin.Manifest
		if p := c.FindPlugin(req.App); p != nil {
			before, _ = p.Approved()
			// The name is all that ties the offer to the plugin that left it.
			if len(p.Settings) > 0 && !folder && c.Auth.Tokens.Paired(req.App) == nil {
				p.Settings = plugins.WithoutSecrets(before, p.Settings)
			}
		}
		peer.Grant(c, req, tok)
		if p := c.FindPlugin(req.App); p != nil && req.Manifest != "" {
			m, _ := p.Approved()
			p.Settings = plugins.KeptSettings(before, m, p.Settings)
		}
		return nil
	}); err != nil {
		if refused {
			s.pairs.Remove(req.ID)
			logx.Infof("pairing: refused the claim of %s: %v", req.Paired(), err)
		}
		return "", err
	}
	if req.Auto || s.win.approved(req.ID) {
		s.win.record(req)
	} else {
		s.win.forget(req.Paired())
	}
	if req.App == monloader.App {
		s.forgetTaggerSets()
	}
	s.pluginsChanged()
	logx.Infof("pairing: issued token to %s", req.Paired())
	if req.Manifest != "" {
		go s.sendSettings(req.App)
	}
	return secret, nil
}

func (s *Server) pluginPairApprove(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	id := r.PathValue("id")
	req, ok := s.pairs.Get(id)
	if !ok {
		s.renderTemplate(w, "partials/plugin_pairing.html", s.pairViewData())
		return
	}
	// A peer monbooru cannot reach would pair dead, so approval waits
	// until the url it will call answers.
	base := s.pairTarget(req)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	isWorker := req.App == contract.AppMonworker
	if isWorker && s.addedByAddress(req.WorkerName()) {
		s.workerPairDecided(w, "warn", req.WorkerName()+" is already listed, added by address; pairing not completed. Remove it first, or start this worker with another MONWORKER_NAME.")
		return
	}
	if !companionApp(req.App) {
		if err := s.caseTwin(req.App); err != nil {
			s.renderTemplate(w, "partials/plugin_pairing.html", s.pairViewData())
			writeActionFlash(w, "warn", req.App+": "+err.Error()+"; pairing not completed.")
			return
		}
	}
	token := ""
	if req.Manifest != "" {
		token = req.PeerToken
	}
	if _, err := peer.HealthOf(ctx, req.App, base, token); err != nil {
		msg := "no api url to reach " + req.App + "; pairing not completed."
		if peer.IsStatusError(err) {
			msg = s.peers.MaskError(req.App, err, token).Error() + " to GET /health at " + base + "; pairing not completed."
		} else if isWorker {
			msg = req.WorkerName() + " is unreachable at " + base + "; pairing not completed. Check that it is running and that this machine can reach it."
		} else if base != "" {
			msg = req.App + " is unreachable at " + base + "; pairing not completed. Check the api url and that it is running."
		}
		if isWorker {
			s.workerPairDecided(w, "warn", msg)
			return
		}
		s.renderTemplate(w, "partials/plugin_pairing.html", s.pairViewData())
		writeActionFlash(w, "warn", msg)
		return
	}
	s.pairs.SetState(id, pairing.Approved)
	logx.Infof("pairing: approved request %s from %s", id, session.ClientIP(r))
	if isWorker {
		s.workerPairDecided(w, "ok", req.WorkerName()+" approved.")
		return
	}
	s.renderTemplate(w, "partials/plugin_pairing.html", s.pairViewData())
	writeActionFlash(w, "ok", req.App+" approved.")
	s.renderPluginRows(w, r, true)
}

func (s *Server) monloaderLightDisconnect(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	if s.pairedWith(monloader.App) {
		if err := s.setPluginPaused(monloader.App, true); err != nil {
			setFlashHeader(w, "Could not save: "+err.Error(), "err", nil)
			s.renderMonloaderLight(w, r, "", "")
			return
		}
		logx.Infof("pairing: monloader link paused from %s", session.ClientIP(r))
	}
	s.renderMonloaderLight(w, r, peer.ConnPaused, "")
}

func (s *Server) monloaderLightReconnect(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	if err := s.setPluginPaused(monloader.App, false); err != nil {
		setFlashHeader(w, "Could not save: "+err.Error(), "err", nil)
		s.renderMonloaderLight(w, r, "", "")
		return
	}
	logx.Infof("pairing: monloader link resumed from %s", session.ClientIP(r))
	s.renderMonloaderLight(w, r, "", "")
}

func (s *Server) renderMonloaderLight(w http.ResponseWriter, r *http.Request, conn, version string) {
	s.renderTemplate(w, "webui/peer_light", s.monloaderLight(conn, version, "", r.FormValue("seen")))
}

func (s *Server) teardownMonloaderPairing(r *http.Request) (saveErr, notifyErr error) {
	notifyErr = s.ml.Teardown(func() error {
		saveErr = s.removePairing(monloader.App)
		return saveErr
	})
	if saveErr != nil {
		logx.Errorf("pairing: remove failed: %v", saveErr)
		return saveErr, nil
	}
	logx.Infof("pairing: removed monloader pairing from %s", session.ClientIP(r))
	return nil, notifyErr
}

func (s *Server) teardownWorkerPairing(r *http.Request, name string) (saveErr, notifyErr error) {
	var url, token string
	s.cfgMu.RLock()
	// A worker added by address holds no pairing to be told the end of.
	if wc := peer.FindWorker(s.cfg, name); wc != nil && !wc.Manual {
		url, token = wc.URL, wc.Token
	}
	s.cfgMu.RUnlock()
	if saveErr = s.removePairing(peer.WorkerKey(name)); saveErr != nil {
		logx.Errorf("pairing: remove worker %s failed: %v", name, saveErr)
		return saveErr, nil
	}
	logx.Infof("pairing: removed worker %s from %s", name, session.ClientIP(r))
	return nil, peer.NotifyTeardown(name, url, token)
}

func (s *Server) removePairing(app string) error {
	err := s.withConfig(func(c *config.Config) error {
		peer.Revoke(c, app)
		return nil
	})
	if err == nil {
		s.pluginsChanged()
		s.win.forget(app)
		if name, ok := peer.WorkerLabel(app); ok {
			tagger.CurrentPool().Forget(name)
		}
		if app == monloader.App {
			s.forgetTaggerSets()
		}
	}
	return err
}
