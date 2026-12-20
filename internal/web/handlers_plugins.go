package web

import (
	"cmp"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/pairing"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/shared/session"
	"github.com/monbooru/monbooru/internal/shared/webui"
)

type pluginRowView struct {
	Name      string
	Version   string
	Address   string
	Conn      string
	Buttons   []config.PluginButton
	TokenName string
	Scopes    []string
	Paused    bool
	Paired    bool
	// Awaiting is an approval the peer has not collected its token for yet.
	Awaiting     bool
	Companion    bool
	APIURL       string
	WebURL       string
	WebURLHint   string
	APIURLPinned string
	WebURLPinned string
	Command      string
	RunState     string
	Refused      string
	// Installed is a plugin found in the plugins folder: its Enable
	// button is the operator's consent to a launch line they never typed.
	Installed      bool
	Enabled        bool
	Withdrawn      bool
	SelfManaged    bool
	AllowInstall   bool
	InstallOffered bool
	// Description and Summary are for a peer that is no contract 2 plugin.
	Description string
	Summary     []string
	V2          *contract2Row
}

func (s *Server) pluginRows() []pluginRowView {
	var managed, paired []pluginRowView
	for _, p := range s.effectivePlugins() {
		// Residue, typically of a folder removed after being enabled: the
		// block stays but earns no row.
		if p.PeerToken == "" && !p.Installed && p.APIURL == "" && p.Refused == "" && p.Contract < 2 {
			continue
		}
		row := pluginRowView{
			Name:      p.Name,
			Version:   s.peers.Version(p.PluginConfig),
			Address:   s.pluginAddress(p.PluginConfig),
			Buttons:   p.Buttons,
			Paused:    p.Paused,
			Installed: p.Installed,
			Enabled:   p.Enabled,
			Refused:   p.Refused,
			Withdrawn: (p.Installed || s.pairedWith(p.Name)) && s.signed.Withdraws("plugins", p.Name),
			V2:        s.contract2Row(p),
		}
		if row.V2 != nil && (p.Dir != "" || row.V2.Live) {
			row.Address = s.pluginBase(p.PluginConfig)
			row.TokenName, row.Scopes = s.pairedTokenInfo(p.Name)
			if row.Address != "" {
				row.Conn = peerConn(false, s.peers.ProbeSeed(p.Name).Conn)
			}
			row.Version = cmp.Or(row.Version, p.Launch.Manifest.Version)
			managed = append(managed, row)
			continue
		}
		if p.PeerToken != "" {
			row.Conn = peerConn(p.Paused, s.peers.ProbeSeed(p.Name).Conn)
			row.TokenName, row.Scopes = s.pairedTokenInfo(p.Name)
			row.Paired = true
		}
		row.Summary = peerSummary(row.Scopes, len(p.Buttons))
		if p.Installed {
			row.Command = p.CommandLine()
			row.RunState = s.peers.State(p.Name)
			managed = append(managed, row)
			continue
		}
		if p.Refused != "" {
			managed = append(managed, row)
			continue
		}
		row.SelfManaged = row.V2 == nil || !row.V2.Gone
		paired = append(paired, row)
	}
	byName := func(a, b pluginRowView) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(managed, byName)
	slices.SortFunc(paired, byName)

	// Rendered even unpaired: its api url is an override an operator may
	// set before pairing.
	rows := make([]pluginRowView, 0, len(managed)+len(paired)+1)
	rows = append(rows, s.monloaderRow())
	rows = append(rows, managed...)
	rows = append(rows, paired...)
	for _, req := range s.pairs.ListApproved() {
		for i := range rows {
			if rows[i].Name == req.App {
				rows[i].Awaiting = true
			}
		}
	}
	return rows
}

func (s *Server) monloaderRow() pluginRowView {
	ml := s.ml.Status()
	s.cfgMu.RLock()
	apiURL, webURL := s.cfg.Monloader.APIURL, s.cfg.Server.MonloaderURL
	apiPinned, webPinned := s.cfg.EnvPinned("monloader.api_url"), s.cfg.EnvPinned("server.monloader_url")
	paused, allow := s.cfg.Monloader.Paused, s.cfg.Monloader.AllowInstall
	s.cfgMu.RUnlock()
	name, scopes := s.pairedTokenInfo(monloader.App)
	summary := peerSummary(scopes, 0)
	if allow {
		summary = append(summary, "can install from the registry")
	}
	return pluginRowView{
		Name:           monloader.App,
		Version:        ml.Version,
		Address:        s.ml.Base(),
		Conn:           peerConn(paused, ml.Conn),
		TokenName:      name,
		Scopes:         scopes,
		Paused:         paused,
		Paired:         s.pairedWith(monloader.App),
		Companion:      true,
		APIURL:         apiURL,
		WebURL:         webURL,
		WebURLHint:     "http://localhost:" + contract.PortMonloader,
		APIURLPinned:   apiPinned,
		WebURLPinned:   webPinned,
		AllowInstall:   allow,
		InstallOffered: allow || s.monloaderHasRegistry(),
		Description:    "Downloads from boorus and other sites, and finds tags for your images.",
		Summary:        summary,
	}
}

func peerSummary(scopes []string, buttons int) []string {
	var out []string
	if may := libraryWords(scopes); may != "" {
		out = append(out, may)
	}
	if buttons > 0 {
		out = append(out, showsIn(buttons))
	}
	return out
}

func (s *Server) monloaderInstallPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	allow := r.FormValue("allow_install") == "1"
	if allow && !s.pairedWith(monloader.App) {
		http.Error(w, "monloader is not paired", http.StatusConflict)
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
		c.Monloader.AllowInstall = allow
		return nil
	}); err != nil {
		s.renderPluginRows(w, r, false)
		writeFlashOOB(w, "flash-plugins", "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("plugins: monloader installs %s from %s", map[bool]string{true: "allowed", false: "refused"}[allow], session.ClientIP(r))
	s.renderPluginRows(w, r, false)
}

func peerConn(paused bool, probe string) string {
	if paused {
		return peer.ConnPaused
	}
	return cmp.Or(probe, "checking")
}

func (s *Server) pairedTokenInfo(app string) (string, []string) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if t := s.cfg.Auth.Tokens.Paired(app); t != nil {
		return t.Name, t.Scopes
	}
	return "", nil
}

// pairedKey changes with any paired token, a re-pair's new one included.
func (s *Server) pairedKey() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	var ids []string
	for _, t := range s.cfg.Auth.Tokens {
		if t.Paired != "" {
			ids = append(ids, t.ID)
		}
	}
	slices.Sort(ids)
	return strings.Join(ids, ".")
}

// rowsKey changes with what the plugin rows show of a pairing or of a plugin
// coming up, so the panel's poll knows to draw them again.
func (s *Server) rowsKey() string {
	key := s.pairedKey()
	for _, p := range s.plugins() {
		if p.Contract < 2 {
			continue
		}
		state := "failing"
		if run := s.peers.State(p.Name); run == "stopped" || run == "running" {
			state = run
			if s.peers.Hello(p.Name) {
				state = "up"
			} else if s.lacksHello(p.Name) {
				state = "silent"
			}
		}
		if _, ok := s.peers.Fault(p.Name); ok {
			state += "!"
		}
		key += "." + p.Name + "-" + state
	}
	return key
}

// The answers carry the nav notice and the settings count too, so a
// decision clears them at once rather than on the next job-status poll.
func (s *Server) pairViewData() map[string]any {
	n := s.pairNotice()
	n.OOB = true
	data := map[string]any{
		"Requests":   s.pendingOffers(),
		"Paired":     s.rowsKey(),
		"Notice":     n,
		"PairKey":    n.Key(),
		"AutoPaired": s.win.list(),
	}
	if closes := s.win.closesAt(); !closes.IsZero() {
		data["WindowSecs"] = int(time.Until(closes).Round(time.Second).Seconds())
		data["WindowLeft"] = countdown(closes)
	}
	return data
}

// A worker's request waits in the Workers section, under its name;
// the notice leads there when no other request waits.
func (s *Server) pairNotice() webui.PairNotice {
	n := webui.PairNotice{Href: "/settings#plugins"}
	workers := 0
	for _, req := range s.pairs.ListPending() {
		name := req.App
		if req.App == contract.AppMonworker {
			name = req.WorkerName()
			workers++
		}
		n.Items = append(n.Items, webui.PairItem{App: name, Source: req.Source, Version: req.Version, Repair: req.Repair, ExpiresAt: req.ExpiresAt()})
	}
	if workers > 0 && workers == len(n.Items) {
		n.Href = "/settings#workers"
	}
	return n
}

type pendingOffer struct {
	peer.Req
	SessionNote bool
	// Asks is what the manifest of a contract 2 offer asks for, About what it
	// says the plugin is.
	Asks  *plugins.Consent
	About string
	// Left is a name with the settings of a plugin that is gone.
	Left bool
}

// A managed plugin is a process on this box, which outranks a session
// already. The offer's name is unauthenticated, so it counts as one only
// from loopback.
func (s *Server) pendingOffers() webui.PairRequests {
	out := webui.PairRequests{Route: "/settings/plugins/pair", Target: "plugin-pairing", Extra: "Buttons"}
	pending := s.pairs.ListPending()
	if len(pending) == 0 {
		return out
	}
	managed, left := map[string]bool{}, map[string]bool{}
	for _, p := range s.effectivePlugins() {
		managed[p.Name] = p.Installed
		left[p.Name] = p.Dir == "" && len(p.Settings) > 0 && !s.pairedWith(p.Name)
	}
	for _, req := range pending {
		if req.App == contract.AppMonworker {
			continue
		}
		ip := net.ParseIP(req.Source)
		local := managed[req.App] && ip != nil && ip.IsLoopback()
		offer := pendingOffer{Req: req, SessionNote: req.OpenOutranksScopes() && !local}
		if m, r := plugin.ParseJSON([]byte(req.Manifest)); req.Manifest != "" && r.Err() == nil {
			asks := plugins.ConsentFor(m)
			offer.Asks, offer.About, out.Extra = &asks, m.Description, "Asks for"
			offer.Left = left[req.App]
		}
		out.Rows = append(out.Rows, webui.PairRow{
			ID: req.ID, App: req.App, Version: req.Version, Source: req.Source, Scopes: req.Scopes,
			Repair: req.Repair, ExpiresAt: req.ExpiresAt(),
			Cell: s.renderHTML("pair_buttons_cell", offer),
		})
	}
	return out
}

func (s *Server) pluginPairingFragment(w http.ResponseWriter, r *http.Request) {
	data := s.pairViewData()
	if r.URL.Query().Get("pair") == data["PairKey"] {
		delete(data, "Notice")
	}
	s.renderTemplate(w, "partials/plugin_pairing.html", data)
	s.win.markSeen()
	if r.URL.Query().Has("paired") && r.URL.Query().Get("paired") != data["Paired"] {
		s.renderPluginRows(w, r, true)
		s.renderAuthTokensOOB(w, r)
	}
}

func (s *Server) pluginPairDeny(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	req, _ := s.pairs.Get(r.PathValue("id"))
	s.pairs.SetState(r.PathValue("id"), pairing.Denied)
	if req.App == contract.AppMonworker {
		s.workerPairDecided(w, pairing.Denied, "")
		return
	}
	s.renderTemplate(w, "partials/plugin_pairing.html", s.pairViewData())
}

func (s *Server) pluginPairRemove(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	saveErr, notifyErr := s.removePeerPairing(r, name)
	s.renderPluginRows(w, r, false)
	s.renderAuthTokensOOB(w, r)
	panel := s.pairViewData()
	panel["OOB"] = true
	s.renderTemplate(w, "partials/plugin_pairing.html", panel)
	if saveErr != nil {
		writeFlashOOB(w, "flash-plugins", "err", "Could not save: "+saveErr.Error())
	} else if notifyErr != nil {
		writeFlashOOB(w, "flash-plugins", "warn", "Removed here, but could not reach "+name+" - remove the pairing there too.")
	}
}

// A save error leaves the pairing as it was and tells no peer; a notify
// error is a peer that could not be told, for the operator to clean up
// there by hand.
func (s *Server) removePeerPairing(r *http.Request, name string) (saveErr, notifyErr error) {
	if name == monloader.App {
		return s.teardownMonloaderPairing(r)
	}
	if worker, ok := peer.WorkerLabel(name); ok {
		return s.teardownWorkerPairing(r, worker)
	}
	if s.ownsToken(name) {
		logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
		return s.disablePlugin(name), nil
	}
	saveErr, notifyErr = s.teardownPluginPairing(name)
	if saveErr != nil {
		return saveErr, nil
	}
	logx.Infof("pairing: removed %s pairing from %s", name, session.ClientIP(r))
	if p, ok := s.effective(name); ok && p.Installed {
		if p.Enabled {
			saveErr = s.setPluginEnabled(name, false)
			s.peers.Retire(s.pairs, name)
		}
		// A folder has no far end to clean up by hand, and the token is
		// revoked either way, so a copy the plugin kept authenticates to
		// nothing.
		return saveErr, nil
	}
	return nil, notifyErr
}

func (s *Server) pluginPause(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	paused := r.FormValue("paused") == "1"
	if err := s.setPluginPaused(name, paused); err != nil {
		s.renderPluginRows(w, r, false)
		writeFlashOOB(w, "flash-plugins", "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("plugins: %s %s from %s", name, map[bool]string{true: "paused", false: "resumed"}[paused], session.ClientIP(r))
	if !paused {
		go s.sendSettings(name)
	}
	s.renderPluginRows(w, r, false)
}

func (s *Server) pluginStart(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	p, ok := s.effective(r.PathValue("name"))
	if ok && p.Installed && s.signed.Withdraws("plugins", p.Name) {
		s.renderPluginRows(w, r, false)
		writeFlashOOB(w, "flash-plugins", "err", p.Name+" is "+contract.ReasonWithdrawn+".")
		return
	}
	if ok && p.Contract2() {
		s.pluginEnable(w, r, p.Name)
		return
	}
	if ok && p.Installed {
		if err := s.caseTwin(p.Name); err != nil {
			s.renderPluginRows(w, r, false)
			writeFlashOOB(w, "flash-plugins", "err", p.Name+" could not start: "+err.Error()+".")
			return
		}
		s.dropApproval(p)
		if err := s.setPluginEnabled(p.Name, true); err != nil {
			s.renderPluginRows(w, r, false)
			writeFlashOOB(w, "flash-plugins", "err", "Could not save: "+err.Error())
			return
		}
		s.peers.Run(p)
		logx.Infof("plugins: started %s from %s", p.Name, session.ClientIP(r))
	}
	s.renderPluginRows(w, r, false)
}

func (s *Server) pluginStop(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	p, ok := s.effective(name)
	if ok && p.Contract2() || s.ownsToken(name) {
		err := s.disablePlugin(name)
		logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
		s.pluginSettled(w, r, name, "is stopped, but that could not be saved", err)
		return
	}
	var err error
	if ok && p.Installed {
		err = s.setPluginEnabled(name, false)
	}
	s.peers.Halt(name)
	logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
	s.renderPluginRows(w, r, false)
	if err != nil {
		writeFlashOOB(w, "flash-plugins", "err", name+" is stopped, but that could not be saved: "+err.Error()+".")
	}
}

func (s *Server) setPluginEnabled(name string, enabled bool) error {
	err := s.withConfig(func(c *config.Config) error {
		plugins.SetEnabled(c, name, enabled)
		return nil
	})
	if err != nil {
		logx.Errorf("plugins: persist enabled=%v for %s: %v", enabled, name, err)
	}
	s.pluginsChanged()
	return err
}

func (s *Server) renderPluginRows(w http.ResponseWriter, r *http.Request, oob bool) {
	s.renderTemplate(w, "partials/plugin_rows.html", map[string]any{
		"Rows": s.pluginRows(),
		"OOB":  oob,
	})
	s.renderScheduleOOB(w)
}

func (s *Server) setPluginPaused(name string, paused bool) error {
	defer s.pluginsChanged()
	return s.withConfig(func(c *config.Config) error {
		peer.SetPaused(c, name, paused)
		return nil
	})
}

func (s *Server) teardownPluginPairing(name string) (saveErr, notifyErr error) {
	p, ok := s.plugin(name)
	if !ok {
		if err := s.removePairing(name); err != nil {
			logx.Errorf("pairing: remove %s failed: %v", name, err)
			return err, nil
		}
		return nil, nil
	}
	// Read the address before removePairing drops the token it may live on.
	base, token := s.pluginAddress(p), p.PeerToken
	if err := s.removePairing(name); err != nil {
		logx.Errorf("pairing: remove %s failed: %v", name, err)
		return err, nil
	}
	return nil, s.peers.Teardown(name, base, token)
}
