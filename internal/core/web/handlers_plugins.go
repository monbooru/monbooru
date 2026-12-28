package web

import (
	"cmp"
	"html/template"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/pair"
	"github.com/monbooru/monwire/plugin"
)

type PluginRowView struct {
	// App is the app the rows are on, the one a peer calls.
	App       string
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
	V2          *Contract2Row
	// Exit is why its process ended, while it waits to start again.
	Exit *plugins.Fault
}

func (s *Library[C]) PluginRows() []PluginRowView {
	var managed, paired []PluginRowView
	for _, p := range s.EffectivePlugins() {
		// Residue, typically of a folder removed after being enabled: the
		// block stays but earns no row.
		if p.PeerToken == "" && !p.Installed && p.APIURL == "" && p.Refused == "" && p.Contract < 2 {
			continue
		}
		row := PluginRowView{
			Name:      p.Name,
			Version:   s.Peers.Version(p.PluginConfig),
			Address:   s.pluginAddress(p.PluginConfig),
			Buttons:   p.Buttons,
			Paused:    p.Paused,
			Installed: p.Installed,
			Enabled:   p.Enabled,
			Refused:   p.Refused,
			Withdrawn: (p.Installed || s.PairedWith(p.Name)) && s.O.Plugins.Withdrawn(p.Name),
			V2:        s.contract2Row(p),
		}
		if f, ok := s.Peers.Exit(p.Name); ok {
			row.Exit = &f
		}
		if row.V2 != nil && (p.Dir != "" || row.V2.Live) {
			row.Address = s.PluginBase(p.PluginConfig)
			row.TokenName, row.Scopes = s.PairedTokenInfo(p.Name)
			if row.Address != "" {
				row.Conn = PeerConn(false, s.Peers.ProbeSeed(p.Name).Conn)
			}
			row.Version = cmp.Or(row.Version, p.Launch.Manifest.Version)
			managed = append(managed, row)
			continue
		}
		if p.PeerToken != "" {
			row.Conn = PeerConn(p.Paused, s.Peers.ProbeSeed(p.Name).Conn)
			row.TokenName, row.Scopes = s.PairedTokenInfo(p.Name)
			row.Paired = true
		}
		row.Summary = PeerSummary(row.Scopes, len(p.Buttons))
		if p.Installed {
			row.Command = p.CommandLine()
			row.RunState = s.Peers.State(p.Name)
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
	byName := func(a, b PluginRowView) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(managed, byName)
	slices.SortFunc(paired, byName)

	// Rendered even unpaired: its api url is an override an operator may
	// set before pairing.
	rows := make([]PluginRowView, 0, len(managed)+len(paired)+len(s.O.Plugins.Kinds))
	for _, k := range s.O.Plugins.Kinds {
		if k.Row != nil {
			rows = append(rows, k.Row())
		}
	}
	rows = append(rows, managed...)
	rows = append(rows, paired...)
	for _, req := range s.Answer.Pairs.ListApproved() {
		for i := range rows {
			if rows[i].Name == req.App {
				rows[i].Awaiting = true
			}
		}
	}
	for i := range rows {
		rows[i].App = s.App()
	}
	return rows
}

func PeerSummary(scopes []string, buttons int) []string {
	var out []string
	if may := libraryWords(scopes); may != "" {
		out = append(out, may)
	}
	if buttons > 0 {
		out = append(out, showsIn(buttons))
	}
	return out
}

func PeerConn(paused bool, probe string) string {
	if paused {
		return link.ConnPaused
	}
	return cmp.Or(probe, "checking")
}

func (s *Library[C]) PairedTokenInfo(app string) (string, []string) {
	if t := s.sharedConf().Auth.Tokens.Paired(app); t != nil {
		return t.Name, t.Scopes
	}
	return "", nil
}

// pairedKey changes with any paired token, a re-pair's new one included.
func (s *Library[C]) PairedKey() string {
	var ids []string
	for _, t := range s.sharedConf().Auth.Tokens {
		if t.Paired != "" {
			ids = append(ids, t.ID)
		}
	}
	slices.Sort(ids)
	return strings.Join(ids, ".")
}

// rowsKey changes with what the plugin rows show of a pairing or of a plugin
// coming up, so the panel's poll knows to draw them again.
func (s *Library[C]) RowsKey() string {
	key := s.PairedKey()
	for _, p := range s.Plugins() {
		if p.Contract < 2 {
			continue
		}
		state := "failing"
		if run := s.Peers.State(p.Name); run == "stopped" || run == "running" {
			state = run
			if s.Peers.Hello(p.Name) {
				state = "up"
			} else if s.lacksHello(p.Name) {
				state = "silent"
			}
		}
		if _, ok := s.Peers.Fault(p.Name); ok {
			state += "!"
		}
		key += "." + p.Name + "-" + state
	}
	return key
}

func (s *Library[C]) revokeOf(a link.Auto) link.Revoke {
	paired := a.App
	if a.Label != "" {
		paired = link.Key(a.App, a.Label)
	}
	if k := s.kindOf(paired); k != nil && k.Revoke != nil {
		return k.Revoke(a)
	}
	return link.Revoke{URL: "/settings/plugins/" + a.App + "/remove", Target: "plugin-rows", Confirm: "Revoke the " + a.App + " pairing?", OK: "Revoke",
		Danger: a.App + " must pair again before it can call " + s.App() + "."}
}

// The answers carry the nav notice and the settings count too, so a
// decision clears them at once rather than on the next job-status poll.
func (s *Library[C]) PairViewData() link.Panel {
	n := s.PairNotice()
	n.OOB = true
	data := link.Panel{
		ID: "plugin-pairing", Poll: "/internal/plugins/pairing", Toggle: "/settings/plugins/pair/window",
		Hint:     s.O.Plugins.PairHint,
		Requests: s.pendingOffers(),
		Paired:   s.RowsKey(),
		Notice:   &n,
		PairKey:  n.Key(),
	}
	s.Answer.Window.Fill(&data, s.revokeOf)
	return data
}

// A labeled request goes under its label. One of a kind with its own
// section waits there; the notice leads there when no other request waits.
func (s *Library[C]) PairNotice() link.Notice {
	n := link.Notice{Href: "/settings#plugins"}
	aside, section := 0, ""
	for _, req := range s.Answer.Pairs.ListPending() {
		name := req.App
		if req.Labeled {
			name = req.Name()
		}
		if k := s.kindOf(req.Paired()); k != nil && k.Section != "" {
			aside, section = aside+1, k.Section
		}
		n.Items = append(n.Items, link.Item{App: name, Source: req.Source, Version: req.Version, Repair: req.Repair, ExpiresAt: req.ExpiresAt()})
	}
	if aside > 0 && aside == len(n.Items) {
		n.Href = section
	}
	return n
}

type pendingOffer struct {
	link.Offer
	Buttons     []plugin.Button
	Warnings    []string
	SessionNote bool
	Asks        *plugins.Consent
	About       string
	// Left is a name with the settings of a plugin that is gone.
	Left bool
}

// A managed plugin is a process on this box, which outranks a session
// already. The offer's name is unauthenticated, so it counts as one only
// from loopback.
func (s *Library[C]) pendingOffers() link.Requests {
	out := link.Requests{Route: "/settings/plugins/pair", Target: "plugin-pairing", Extra: "Buttons"}
	var managed, left map[string]bool
	out.Rows = s.Answer.Pending(func(req link.Offer) (template.HTML, bool) {
		k := s.kindOf(req.Paired())
		if k != nil && k.Section != "" {
			return "", false
		}
		if managed == nil {
			managed, left = map[string]bool{}, map[string]bool{}
			for _, p := range s.EffectivePlugins() {
				managed[p.Name] = p.Installed
				left[p.Name] = p.Dir == "" && len(p.Settings) > 0 && !s.PairedWith(p.Name)
			}
		}
		ip := net.ParseIP(req.Source)
		local := managed[req.App] && ip != nil && ip.IsLoopback()
		offered := plugins.KeptOf(req)
		offer := pendingOffer{Offer: req, Buttons: offered.Buttons, Warnings: offered.Warnings, SessionNote: plugins.OpenOutranksScopes(req) && !local}
		if k != nil && k.Asks != "" {
			offer.About, out.Extra = k.Asks, "Asks for"
		}
		if m, r := plugins.Host().ParseJSON([]byte(offered.Manifest)); offered.Manifest != "" && r.Err() == nil {
			asks := plugins.ConsentFor(m)
			offer.Asks, offer.About, out.Extra = &asks, m.Description, "Asks for"
			offer.Left = left[req.App]
			offer.SessionNote = plugins.AsksOf(m).Pages && !slices.Contains(m.Grants, plugin.GrantWrite) && !local
		}
		return s.RenderHTML("pair_buttons_cell", offer), true
	})
	return out
}

func (s *Library[C]) PluginPairingFragment(w http.ResponseWriter, r *http.Request) {
	data := s.PairViewData()
	if r.URL.Query().Get("pair") == data.PairKey {
		data.Notice = nil
	}
	s.RenderTemplate(w, "link/panel", data)
	s.Answer.Window.MarkSeen()
	if r.URL.Query().Has("paired") && r.URL.Query().Get("paired") != data.Paired {
		s.RenderPluginRows(w, r, true)
		s.RenderAuthTokensOOB(w, r)
	}
}

func (s *Library[C]) PluginPairDeny(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	req, _ := s.Answer.Pairs.Get(r.PathValue("id"))
	s.Answer.Pairs.SetState(r.PathValue("id"), pair.Denied)
	if k := s.kindOf(req.Paired()); k != nil && k.Decided != nil {
		k.Decided(w, "ok", req.Name()+" denied.")
		return
	}
	s.RenderTemplate(w, "link/panel", s.PairViewData())
	shell.WriteActionFlash(w, "ok", cmp.Or(req.App, "Request")+" denied.")
}

func (s *Library[C]) PluginPairRemove(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	saveErr, notifyErr := s.RemovePeerPairing(r, name)
	s.RenderPluginRows(w, r, false)
	s.RenderAuthTokensOOB(w, r)
	panel := s.PairViewData()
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
func (s *Library[C]) RemovePeerPairing(r *http.Request, name string) (saveErr, notifyErr error) {
	if k := s.kindOf(name); k != nil {
		return k.Remove(r, name)
	}
	if s.OwnsToken(name) {
		logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
		return s.DisablePlugin(name), nil
	}
	saveErr, notifyErr = s.TeardownPluginPairing(name)
	if saveErr != nil {
		return saveErr, nil
	}
	logx.Infof("pairing: removed %s pairing from %s", name, session.ClientIP(r))
	if p, ok := s.Effective(name); ok && p.Installed {
		if p.Enabled {
			saveErr = s.SetPluginEnabled(name, false)
			s.Peers.Retire(s.Answer.Pairs, name)
		}
		// A folder has no far end to clean up by hand, and the token is
		// revoked either way, so a copy the plugin kept authenticates to
		// nothing.
		return saveErr, nil
	}
	return nil, notifyErr
}

func (s *Library[C]) PluginPause(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	paused := r.FormValue("paused") == "1"
	if err := s.SetPluginPaused(name, paused); err != nil {
		s.RenderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	state := map[bool]string{true: "paused", false: "resumed"}[paused]
	logx.Infof("plugins: %s %s from %s", name, state, session.ClientIP(r))
	if !paused {
		go s.SendSettings(name)
	}
	s.RenderPluginRows(w, r, false)
	shell.WriteActionFlash(w, "ok", name+" "+state+".")
}

func (s *Library[C]) PluginStart(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	p, ok := s.Effective(r.PathValue("name"))
	if ok && p.Installed && s.O.Plugins.Withdrawn(p.Name) {
		s.RenderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", p.Name+" is "+install.ReasonWithdrawn+".")
		return
	}
	if ok && p.Contract2() {
		s.pluginEnable(w, r, p.Name)
		return
	}
	if !ok || !p.Installed {
		s.RenderPluginRows(w, r, false)
		return
	}
	if err := s.CaseTwin(p.Name); err != nil {
		s.RenderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", p.Name+" could not start: "+err.Error()+".")
		return
	}
	s.dropApproval(p)
	if err := s.SetPluginEnabled(p.Name, true); err != nil {
		s.RenderPluginRows(w, r, false)
		shell.WriteActionFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	s.Peers.Run(p)
	logx.Infof("plugins: started %s from %s", p.Name, session.ClientIP(r))
	s.RenderPluginRows(w, r, false)
	shell.WriteActionFlash(w, "ok", p.Name+" enabled.")
}

func (s *Library[C]) PluginStop(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	p, ok := s.Effective(name)
	if ok && p.Contract2() || s.OwnsToken(name) {
		err := s.DisablePlugin(name)
		logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
		s.pluginSettled(w, r, name, "disabled", "is stopped, but that could not be saved", err)
		return
	}
	var err error
	if ok && p.Installed {
		err = s.SetPluginEnabled(name, false)
	}
	s.Peers.Halt(name)
	logx.Infof("plugins: stopped %s from %s", name, session.ClientIP(r))
	s.RenderPluginRows(w, r, false)
	if err != nil {
		shell.WriteActionFlash(w, "err", name+" is stopped, but that could not be saved: "+err.Error()+".")
		return
	}
	shell.WriteActionFlash(w, "ok", name+" disabled.")
}

func (s *Library[C]) SetPluginEnabled(name string, enabled bool) error {
	err := s.WithConfig(func(c *C) error {
		plugins.SetEnabled(s.pluginsOf(c), name, enabled)
		return nil
	})
	if err != nil {
		logx.Errorf("plugins: persist enabled=%v for %s: %v", enabled, name, err)
	}
	s.PluginsChanged()
	return err
}

func (s *Library[C]) RenderPluginRows(w http.ResponseWriter, r *http.Request, oob bool) {
	s.RenderTemplate(w, "partials/plugin_rows.html", map[string]any{
		"Rows": s.PluginRows(),
		"OOB":  oob,
	})
	s.O.Plugins.Redrawn(w)
}

func (s *Library[C]) SetPluginPaused(name string, paused bool) error {
	defer s.PluginsChanged()
	return s.WithConfig(func(c *C) error {
		if k := s.kindOf(name); k != nil && k.Pause != nil {
			k.Pause(c, paused)
			return nil
		}
		plugins.SetPaused(s.pluginsOf(c), name, paused)
		return nil
	})
}

func (s *Library[C]) TeardownPluginPairing(name string) (saveErr, notifyErr error) {
	p, ok := s.Plugin(name)
	if !ok {
		if err := s.removePluginPairing(name); err != nil {
			logx.Errorf("pairing: remove %s failed: %v", name, err)
			return err, nil
		}
		return nil, nil
	}
	// Read the address before removePluginPairing drops the token it may live on.
	base, token := s.pluginAddress(p), p.PeerToken
	if err := s.removePluginPairing(name); err != nil {
		logx.Errorf("pairing: remove %s failed: %v", name, err)
		return err, nil
	}
	return nil, s.Peers.Teardown(name, base, token)
}

func (s *Library[C]) removePluginPairing(name string) error {
	err := s.WithConfig(func(c *C) error {
		s.revokePairing(c, name)
		return nil
	})
	if err == nil {
		s.PluginsChanged()
		s.Answer.Window.Forget(name)
	}
	return err
}
