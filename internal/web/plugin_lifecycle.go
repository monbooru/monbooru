package web

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/session"
)

var (
	errAsksMore     = errors.New("it asks for more than you approved")
	errNotApproved  = errors.New("it is not approved yet")
	errAsksChanged  = errors.New("it asks for something else since you opened the dialog")
	errNotInstalled = errors.New("it is no longer in the plugins folder")
	errWithdrawn    = errors.New("it is " + contract.ReasonWithdrawn)
)

// pluginsChanged runs once a config write may have moved what plugins.Heard
// says, before a plugin starts on it. The caller holds no gallery lock.
func (s *Server) pluginsChanged() {
	s.syncEventTypes()
	// A step of the schedule may have come or gone with the plugin.
	s.sched.RequestReload()
}

func (s *Server) ownsToken(name string) bool {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	t := s.cfg.Auth.Tokens.Paired(name)
	return t != nil && t.Class == apitoken.ClassPlugin
}

// pluginDataDir is the plugin's own folder for what it keeps, outside the
// one its code is in. Absolute: the process has another working directory.
func (s *Server) pluginDataDir(name string) (string, error) {
	return filepath.Abs(filepath.Join(s.dataPath(), config.PluginDataDir, name))
}

// startPlugins runs at boot, before any request: a token left by a monbooru
// that was killed opens nothing again.
func (s *Server) startPlugins() {
	s.revokePlugins(func(string) bool { return true })
	s.endUnapproved()
	var rest []plugins.Effective
	for _, e := range s.effectivePlugins() {
		if !e.Contract2() || !e.Enabled {
			s.dropApproval(e)
			rest = append(rest, e)
			continue
		}
		release := s.peers.Hold(e.Name)
		if err := s.runPlugin(e); err != nil {
			logx.Warnf("plugins: %s not started: %v", e.Name, err)
		}
		release()
	}
	s.peers.StartManaged(rest)
}

// endUnapproved ends the pairing of a plugin that runs on its own and whose
// approval the config file lost, as a monbooru older than contract 2 leaves
// it: it offers itself again, and its block says why it has to.
func (s *Server) endUnapproved() {
	cfg := s.cfgSnapshot()
	var lost []string
	for _, t := range cfg.Auth.Tokens {
		if t.Class != apitoken.ClassPluginPaired {
			continue
		}
		p := cfg.FindPlugin(t.Paired)
		if p != nil {
			if _, ok := p.Approved(); ok {
				continue
			}
		}
		lost = append(lost, t.Paired)
	}
	if len(lost) == 0 {
		return
	}
	_ = s.writeConfig(func(c *config.Config) error {
		for _, name := range lost {
			if p := c.FindPlugin(name); p != nil {
				p.Contract, p.Manifest = plugins.Contract, ""
			}
			peer.Revoke(c, name)
		}
		return nil
	}, true)
	logx.Warnf("plugins: the approval of %s is no longer in the config file: each has to pair again", strings.Join(lost, ", "))
}

// dropApproval clears what was approved for a folder that went back to
// contract 1, whose rights are a pairing's.
func (s *Server) dropApproval(e plugins.Effective) {
	if !e.Installed || e.Folder >= 2 || e.Contract < 2 {
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
		if p := c.FindPlugin(e.Name); p != nil {
			p.Contract, p.Manifest = 0, ""
		}
		return nil
	}); err != nil {
		logx.Errorf("plugins: %s: %v", e.Name, err)
	}
}

// runPlugin starts the plugin, or turns it off when its folder asks for more
// than was approved. The caller holds it.
func (s *Server) runPlugin(e plugins.Effective) error {
	more := e.More()
	if more.Empty() {
		return s.startPlugin(e)
	}
	s.peers.MarkDown(e.Name)
	_ = s.setPluginEnabled(e.Name, false)
	if _, ok := e.Approved(); !ok {
		return errNotApproved
	}
	return fmt.Errorf("%w: %s", errAsksMore, plugins.Names(more))
}

// startPlugin runs the plugin on a new token, the old one's end. The caller
// holds it. One that runs, or waits out a crash, keeps the token it has: its
// process could not learn of another.
func (s *Server) startPlugin(e plugins.Effective) error {
	if s.peers.State(e.Name) != "stopped" {
		return nil
	}
	dir, err := s.pluginDataDir(e.Name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("its data folder: %w", err)
	}
	m := e.Launch.Manifest
	tok, secret := apitoken.New(e.Name+" (plugin)", plugins.Scopes(m))
	tok.Paired, tok.Class = e.Name, apitoken.ClassPlugin
	if err := s.withConfig(func(c *config.Config) error {
		c.Auth.Tokens = slices.DeleteFunc(c.Auth.Tokens, func(t apitoken.Token) bool { return t.Paired == e.Name })
		c.Auth.Tokens = append(c.Auth.Tokens, tok)
		if p := c.FindPlugin(e.Name); p != nil {
			p.PeerToken, p.Buttons, p.Version, p.Paused = "", nil, m.Version, false
		}
		return plugins.Approve(c, e)
	}); err != nil {
		return err
	}
	s.pluginsChanged()
	s.peers.ForgetHello(e.Name)
	s.peers.ForgetFault(e.Name)
	e.Launch.Env = append(slices.Clone(e.Launch.Env),
		"MONBOORU_TOKEN="+secret, "MONBOORU_PLUGIN="+e.Name, "MONBOORU_PLUGIN_DATA="+dir, fmt.Sprintf("MONBOORU_CONTRACT=%d", plugins.Contract))
	e.Launch.Secrets = []string{secret}
	if !s.peers.Run(e) {
		s.revokePlugin(e.Name)
	}
	return nil
}

// stopPlugin ends the process, then its token. The caller holds it.
func (s *Server) stopPlugin(name string) {
	s.peers.Halt(name)
	s.revokePlugin(name)
	s.peers.ForgetHello(name)
}

func (s *Server) revokePlugin(name string) {
	s.revokePlugins(func(n string) bool { return n == name })
}

func (s *Server) revokePlugins(match func(name string) bool) {
	owned := func(t apitoken.Token) bool { return t.Class == apitoken.ClassPlugin && match(t.Paired) }
	if !slices.ContainsFunc(s.cfgSnapshot().Auth.Tokens, owned) {
		return
	}
	// What a file that cannot be written keeps, the next start drops first.
	_ = s.writeConfig(func(c *config.Config) error {
		for _, t := range c.Auth.Tokens {
			if p := c.FindPlugin(t.Paired); p != nil && owned(t) {
				p.PeerToken = ""
			}
		}
		c.Auth.Tokens = slices.DeleteFunc(c.Auth.Tokens, owned)
		return nil
	}, true)
}

// enablePlugin approves what the operator read, seen, and runs the plugin.
func (s *Server) enablePlugin(name, seen string) error {
	defer s.peers.Hold(name)()
	e, ok := s.effective(name)
	switch {
	case !ok || !e.Contract2():
		return errNotInstalled
	case s.signed.Withdraws("plugins", name):
		return errWithdrawn
	case e.Enabled && s.peers.State(name) != "stopped":
		return nil
	case seen != e.Seen():
		return errAsksChanged
	}
	if err := s.withConfig(func(c *config.Config) error {
		if err := plugins.CaseTwin(c, name); err != nil {
			return err
		}
		plugins.SetEnabled(c, name, true)
		return plugins.Approve(c, e)
	}); err != nil {
		return err
	}
	// An offer made under the name before the folder came has lost its place.
	s.pairs.DropPending(name)
	return s.startPlugin(e)
}

func (s *Server) restartPlugin(name string) error {
	defer s.peers.Hold(name)()
	s.stopPlugin(name)
	e, ok := s.effective(name)
	switch {
	case ok && e.Refused != "":
		return errors.New(e.Refused)
	case !ok || !e.Contract2():
		return errNotInstalled
	case s.signed.Withdraws("plugins", name):
		return errWithdrawn
	case !e.Enabled:
		return nil
	}
	return s.runPlugin(e)
}

func (s *Server) disablePlugin(name string) error {
	defer s.peers.Hold(name)()
	return s.turnOff(name)
}

// turnOff stops the plugin whatever the file took: the click asked for that
// first. The caller holds it.
func (s *Server) turnOff(name string) error {
	err := s.withConfig(func(c *config.Config) error {
		plugins.SetEnabled(c, name, false)
		return nil
	})
	s.pluginsChanged()
	s.stopPlugin(name)
	return err
}

func (s *Server) pluginEnableDialog(w http.ResponseWriter, r *http.Request) {
	e, ok := s.effective(r.PathValue("name"))
	if !ok || !e.Contract2() {
		http.Error(w, "No such plugin.", http.StatusNotFound)
		return
	}
	all, more := plugins.ConsentFor(e.Launch.Manifest), e.More()
	data := map[string]any{"Name": e.Name, "About": e.Launch.Manifest.Description, "Command": e.CommandLine(), "All": all,
		"Warnings": e.Launch.Warnings, "Seen": e.Seen()}
	if _, approved := e.Approved(); approved && !more.Empty() {
		data["More"] = plugins.ConsentMore(more)
	}
	s.renderTemplate(w, "partials/plugin_enable_dialog.html", data)
}

func (s *Server) pluginEnable(w http.ResponseWriter, r *http.Request, name string) {
	err := s.enablePlugin(name, r.FormValue("seen"))
	if err == nil {
		logx.Infof("plugins: started %s from %s", name, session.ClientIP(r))
	}
	s.pluginSettled(w, r, name, "enabled", "could not start", err)
}

func (s *Server) pluginRestart(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	err := s.restartPlugin(name)
	logx.Infof("plugins: restarted %s from %s", name, session.ClientIP(r))
	s.pluginSettled(w, r, name, "restarted", "could not restart", err)
}

// pluginSettled redraws what a change of a plugin's state shows in, and says
// how it ended.
func (s *Server) pluginSettled(w http.ResponseWriter, r *http.Request, name, done, failed string, err error) {
	s.renderPluginRows(w, r, false)
	s.renderAuthTokensOOB(w, r)
	if err != nil {
		logx.Warnf("plugins: %s %s: %v", name, failed, err)
		writeActionFlash(w, "err", name+" "+failed+": "+err.Error()+".")
		return
	}
	writeActionFlash(w, "ok", name+" "+done+".")
}
