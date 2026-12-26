package web

import (
	"cmp"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/pair"
	"github.com/monbooru/monwire/plugin"
)

type pluginRowView struct {
	Name      string
	Version   string
	Address   string
	Conn      string
	Buttons   []plugin.Button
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
	// Exit is why its process ended, while it waits to start again.
	Exit *plugins.Fault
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
		if f, ok := s.peers.Exit(p.Name); ok {
			row.Exit = &f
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
	for _, req := range s.answer.Pairs.ListApproved() {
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
	paired, offered := s.pairedWith(monloader.App), allow || s.monloaderHasRegistry()
	summary := append([]string{"addresses"}, peerSummary(scopes, 0)...)
	if paired && offered {
		installs := "installs off"
		if allow {
			installs = "installs on"
		}
		summary = append(summary, installs)
	}
	return pluginRowView{
		Name:           monloader.App,
		Version:        ml.Version,
		Address:        s.ml.Base(),
		Conn:           peerConn(paused, ml.Conn),
		TokenName:      name,
		Scopes:         scopes,
		Paused:         paused,
		Paired:         paired,
		Companion:      true,
		APIURL:         apiURL,
		WebURL:         webURL,
		WebURLHint:     "http://localhost:" + monwire.PortMonloader,
		APIURLPinned:   apiPinned,
		WebURLPinned:   webPinned,
		AllowInstall:   allow,
		InstallOffered: offered,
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

func peerConn(paused bool, probe string) string {
	if paused {
		return link.ConnPaused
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

func revokeOf(a link.Auto) link.Revoke {
	if a.Label != "" {
		return link.Revoke{URL: "/settings/workers/" + a.Label + "/remove", Target: "tagger-workers", Confirm: "Remove the worker " + a.Label + "?", OK: "Remove",
			Danger: a.Label + " must pair again before monbooru can tag with it."}
	}
	return link.Revoke{URL: "/settings/plugins/" + a.App + "/remove", Target: "plugin-rows", Confirm: "Revoke the " + a.App + " pairing?", OK: "Revoke",
		Danger: a.App + " must pair again before it can call monbooru."}
}

// The answers carry the nav notice and the settings count too, so a
// decision clears them at once rather than on the next job-status poll.
func (s *Server) pairViewData() link.Panel {
	n := s.pairNotice()
	n.OOB = true
	data := link.Panel{
		ID: "plugin-pairing", Poll: "/internal/plugins/pairing", Toggle: "/settings/plugins/pair/window",
		Hint:     "Approves monloader and workers automatically.",
		Requests: s.pendingOffers(),
		Paired:   s.rowsKey(),
		Notice:   &n,
		PairKey:  n.Key(),
	}
	s.answer.Window.Fill(&data, revokeOf)
	return data
}

// A worker's request waits in the Workers section, under its name;
// the notice leads there when no other request waits.
func (s *Server) pairNotice() link.Notice {
	n := link.Notice{Href: "/settings#plugins"}
	workers := 0
	for _, req := range s.answer.Pairs.ListPending() {
		name := req.App
		if req.App == monwire.AppMonworker {
			name = req.Name()
			workers++
		}
		n.Items = append(n.Items, link.Item{App: name, Source: req.Source, Version: req.Version, Repair: req.Repair, ExpiresAt: req.ExpiresAt()})
	}
	if workers > 0 && workers == len(n.Items) {
		n.Href = "/settings#workers"
	}
	return n
}

type pendingOffer struct {
	link.Offer
	SessionNote bool
	Asks        *plugins.Consent
	About       string
	// Left is a name with the settings of a plugin that is gone.
	Left bool
}

// A managed plugin is a process on this box, which outranks a session
// already. The offer's name is unauthenticated, so it counts as one only
// from loopback.
func (s *Server) pendingOffers() link.Requests {
	out := link.Requests{Route: "/settings/plugins/pair", Target: "plugin-pairing", Extra: "Buttons"}
	pending := s.answer.Pairs.ListPending()
	if len(pending) == 0 {
		return out
	}
	managed, left := map[string]bool{}, map[string]bool{}
	for _, p := range s.effectivePlugins() {
		managed[p.Name] = p.Installed
		left[p.Name] = p.Dir == "" && len(p.Settings) > 0 && !s.pairedWith(p.Name)
	}
	for _, req := range pending {
		if req.App == monwire.AppMonworker {
			continue
		}
		ip := net.ParseIP(req.Source)
		local := managed[req.App] && ip != nil && ip.IsLoopback()
		offer := pendingOffer{Offer: req, SessionNote: req.OpenOutranksScopes() && !local}
		if m, r := plugin.ParseJSON([]byte(req.Manifest)); req.Manifest != "" && r.Err() == nil {
			asks := plugins.ConsentFor(m)
			offer.Asks, offer.About, out.Extra = &asks, m.Description, "Asks for"
			offer.Left = left[req.App]
			offer.SessionNote = plugins.AsksOf(m).Pages && !slices.Contains(m.Grants, plugin.GrantWrite) && !local
		}
		out.Rows = append(out.Rows, link.Row{
			ID: req.ID, App: req.App, Version: req.Version, Source: req.Source, Scopes: req.Scopes,
			Repair: req.Repair, ExpiresAt: req.ExpiresAt(),
			Cell: s.RenderHTML("pair_buttons_cell", offer),
		})
	}
	return out
}

func (s *Server) pluginPairingFragment(w http.ResponseWriter, r *http.Request) {
	data := s.pairViewData()
	if r.URL.Query().Get("pair") == data.PairKey {
		data.Notice = nil
	}
	s.RenderTemplate(w, "link/panel", data)
	s.answer.Window.MarkSeen()
	if r.URL.Query().Has("paired") && r.URL.Query().Get("paired") != data.Paired {
		s.renderPluginRows(w, r, true)
		s.RenderAuthTokensOOB(w, r)
	}
}

func (s *Server) pluginPairDeny(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	req, _ := s.answer.Pairs.Get(r.PathValue("id"))
	s.answer.Pairs.SetState(r.PathValue("id"), pair.Denied)
	if req.App == monwire.AppMonworker {
		s.workerPairDecided(w, "ok", req.Name()+" denied.")
		return
	}
	s.RenderTemplate(w, "link/panel", s.pairViewData())
	shell.WriteActionFlash(w, "ok", cmp.Or(req.App, "Request")+" denied.")
}

func (s *Server) pluginPairRemove(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	saveErr, notifyErr := s.removePeerPairing(r, name)
	s.renderPluginRows(w, r, false)
	s.RenderAuthTokensOOB(w, r)
	panel := s.pairViewData()
	panel.OOB = true
	s.RenderTemplate(w, "link/panel", panel)
	switch {
	case saveErr != nil:
		shell.WriteActionFlash(w, "err", "Could not save: "+saveErr.Error())
	case notifyErr != nil:
		shell.WriteActionFlash(w, "warn", "Removed here, but could not reach "+name+" - remove the pairing there too.")
	default:
		shell.WriteActionFlash(w, "ok", name+" removed.")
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
			s.peers.Retire(s.answer.Pairs, name)
		}
		// A folder has no far end to clean up by hand, and the token is
		// revoked either way, so a copy the plugin kept authenticates to
		// nothing.
		return saveErr, nil
	}
	return nil, notifyErr
}

func (s *Server) pluginPause(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	paused := r.FormValue("paused") == "1"
	if err := s.setPluginPaused(name, paused); err != nil {
		s.renderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	state := map[bool]string{true: "paused", false: "resumed"}[paused]
	logx.Infof("plugins: %s %s from %s", name, state, session.ClientIP(r))
	if !paused {
		go s.sendSettings(name)
	}
	s.renderPluginRows(w, r, false)
	shell.WriteActionFlash(w, "ok", name+" "+state+".")
}

func (s *Server) pluginStart(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	p, ok := s.effective(r.PathValue("name"))
	if ok && p.Installed && s.signed.Withdraws("plugins", p.Name) {
		s.renderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", p.Name+" is "+install.ReasonWithdrawn+".")
		return
	}
	if ok && p.Contract2() {
		s.pluginEnable(w, r, p.Name)
		return
	}
	if !ok || !p.Installed {
		s.renderPluginRows(w, r, false)
		return
	}
	if err := s.caseTwin(p.Name); err != nil {
		s.renderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", p.Name+" could not start: "+err.Error()+".")
		return
	}
	s.dropApproval(p)
	if err := s.setPluginEnabled(p.Name, true); err != nil {
		s.renderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	s.peers.Run(p)
	logx.Infof("plugins: started %s from %s", p.Name, session.ClientIP(r))
	s.renderPluginRows(w, r, false)
	shell.WriteActionFlash(w, "ok", p.Name+" enabled.")
}

func (s *Server) pluginStop(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	p, ok := s.effective(name)
	if ok && p.Contract2() || s.ownsToken(name) {
		err := s.disablePlugin(name)
		logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
		s.pluginSettled(w, r, name, "disabled", "is stopped, but that could not be saved", err)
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
		shell.WriteActionFlash(w, "err", name+" is stopped, but that could not be saved: "+err.Error()+".")
		return
	}
	shell.WriteActionFlash(w, "ok", name+" disabled.")
}

func (s *Server) setPluginEnabled(name string, enabled bool) error {
	err := s.WithConfig(func(c *config.Config) error {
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
	s.RenderTemplate(w, "partials/plugin_rows.html", map[string]any{
		"Rows": s.pluginRows(),
		"OOB":  oob,
	})
	s.renderScheduleOOB(w)
}

func (s *Server) setPluginPaused(name string, paused bool) error {
	defer s.pluginsChanged()
	return s.WithConfig(func(c *config.Config) error {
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
