package web

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire/install"
)

var (
	errAsksMore     = errors.New("it asks for more than you approved")
	ErrNotApproved  = errors.New("it is not approved yet")
	errAsksChanged  = errors.New("it asks for something else since you opened the dialog")
	ErrNotInstalled = errors.New("it is no longer in the plugins folder")
	errWithdrawn    = errors.New("it is " + install.ReasonWithdrawn)
)

// pluginsChanged runs once a config write may have moved what plugins.Heard
// says, before a plugin starts on it. The caller holds no gallery lock.
func (s *Library[C]) PluginsChanged() {
	s.SyncEventTypes()
	// A step of the schedule may have come or gone with the plugin.
	s.Sched.RequestReload()
}

func (s *Library[C]) OwnsToken(name string) bool {
	t := s.sharedConf().Auth.Tokens.Paired(name)
	return t != nil && t.Class == apitoken.ClassPlugin
}

// pluginDataDir is the plugin's own folder for what it keeps, outside the
// one its code is in. Absolute: the process has another working directory.
func (s *Library[C]) PluginDataDir(name string) (string, error) {
	return filepath.Abs(filepath.Join(s.conf().Paths.DataPath, gallery.PluginDataDir, name))
}

// startPlugins runs at boot, before any request: a token left by an app
// that was killed opens nothing again.
func (s *Library[C]) StartPlugins() {
	s.RevokePlugins(func(string) bool { return true })
	s.EndUnapproved()
	var rest []plugins.Effective
	for _, e := range s.EffectivePlugins() {
		if !e.Contract2() || !e.Enabled {
			s.dropApproval(e)
			rest = append(rest, e)
			continue
		}
		release := s.Peers.Hold(e.Name)
		if err := s.RunPlugin(e); err != nil {
			logx.Warnf("plugins: %s not started: %v", e.Name, err)
		}
		release()
	}
	s.Peers.StartManaged(rest)
}

// endUnapproved ends the pairing of a plugin that runs on its own and whose
// approval the config file lost, as an app older than contract 2 leaves
// it: it offers itself again, and its block says why it has to.
func (s *Library[C]) EndUnapproved() {
	pc := s.conf().Plugins
	var lost []string
	for _, t := range pc.APITokens() {
		if t.Class != apitoken.ClassPluginPaired {
			continue
		}
		p := plugins.Find(*pc.PluginBlocks(), t.Paired)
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
	_ = s.WriteConfig(func(c *C) error {
		for _, name := range lost {
			if p := plugins.Find(*s.pluginsOf(c).PluginBlocks(), name); p != nil {
				p.Contract, p.Manifest = plugins.Contract, ""
			}
			s.revokePairing(c, name)
		}
		return nil
	}, true)
	logx.Warnf("plugins: the approval of %s is no longer in the config file: each has to pair again", strings.Join(lost, ", "))
}

// dropApproval clears what was approved for a folder that went back to
// contract 1, whose rights are a pairing's.
func (s *Library[C]) dropApproval(e plugins.Effective) {
	if !e.Installed || e.Folder >= 2 || e.Contract < 2 {
		return
	}
	if err := s.WithConfig(func(c *C) error {
		if p := plugins.Find(*s.pluginsOf(c).PluginBlocks(), e.Name); p != nil {
			p.Contract, p.Manifest = 0, ""
		}
		return nil
	}); err != nil {
		logx.Errorf("plugins: %s: %v", e.Name, err)
	}
}

// runPlugin starts the plugin, or turns it off when its folder asks for more
// than was approved. The caller holds it.
func (s *Library[C]) RunPlugin(e plugins.Effective) error {
	more := e.More()
	if more.Empty() {
		return s.startPlugin(e)
	}
	s.Peers.MarkDown(e.Name)
	_ = s.SetPluginEnabled(e.Name, false)
	if _, ok := e.Approved(); !ok {
		return ErrNotApproved
	}
	return fmt.Errorf("%w: %s", errAsksMore, plugins.Names(more))
}

// startPlugin runs the plugin on a new token, the old one's end. The caller
// holds it. One that runs, or waits out a crash, keeps the token it has: its
// process could not learn of another.
func (s *Library[C]) startPlugin(e plugins.Effective) error {
	if s.Peers.State(e.Name) != "stopped" {
		return nil
	}
	dir, err := s.PluginDataDir(e.Name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("its data folder: %w", err)
	}
	m := e.Launch.Manifest
	tok, secret := apitoken.New(e.Name+" (plugin)", plugins.Scopes(m))
	tok.Paired, tok.Class = e.Name, apitoken.ClassPlugin
	if err := s.WithConfig(func(c *C) error {
		auth, pc := s.Conf.Shared(c).Auth, s.pluginsOf(c)
		auth.Tokens = slices.DeleteFunc(auth.Tokens, func(t apitoken.Token) bool { return t.Paired == e.Name })
		auth.Tokens = append(auth.Tokens, tok)
		if p := plugins.Find(*pc.PluginBlocks(), e.Name); p != nil {
			p.PeerToken, p.Buttons, p.Version, p.Paused = "", nil, m.Version, false
		}
		return plugins.Approve(pc, e)
	}); err != nil {
		return err
	}
	s.PluginsChanged()
	s.Peers.ForgetHello(e.Name)
	s.Peers.ForgetFault(e.Name)
	e.Launch.Env = append(slices.Clone(e.Launch.Env), plugins.LaunchEnv(secret, e.Name, dir)...)
	e.Launch.Secrets = []string{secret}
	if !s.Peers.Run(e) {
		s.revokePlugin(e.Name)
	}
	return nil
}

// stopPlugin ends the process, then its token. The caller holds it.
func (s *Library[C]) StopPlugin(name string) {
	s.Peers.Halt(name)
	s.revokePlugin(name)
	s.Peers.ForgetHello(name)
}

func (s *Library[C]) revokePlugin(name string) {
	s.RevokePlugins(func(n string) bool { return n == name })
}

func (s *Library[C]) RevokePlugins(match func(name string) bool) {
	owned := func(t apitoken.Token) bool { return t.Class == apitoken.ClassPlugin && match(t.Paired) }
	if !slices.ContainsFunc(s.sharedConf().Auth.Tokens, owned) {
		return
	}
	// What a file that cannot be written keeps, the next start drops first.
	_ = s.WriteConfig(func(c *C) error {
		auth, blocks := s.Conf.Shared(c).Auth, *s.pluginsOf(c).PluginBlocks()
		for _, t := range auth.Tokens {
			if p := plugins.Find(blocks, t.Paired); p != nil && owned(t) {
				p.PeerToken = ""
			}
		}
		auth.Tokens = slices.DeleteFunc(auth.Tokens, owned)
		return nil
	}, true)
}

// seen is what the Enable dialog showed: asks that changed since are refused.
func (s *Library[C]) EnablePlugin(name, seen string) error {
	defer s.Peers.Hold(name)()
	e, ok := s.Effective(name)
	switch {
	case !ok || !e.Contract2():
		return ErrNotInstalled
	case s.O.Plugins.Withdrawn(name):
		return errWithdrawn
	case e.Enabled && s.Peers.State(name) != "stopped":
		return nil
	case seen != e.Seen():
		return errAsksChanged
	}
	if err := s.WithConfig(func(c *C) error {
		pc := s.pluginsOf(c)
		if err := plugins.CaseTwin(pc, name); err != nil {
			return err
		}
		plugins.SetEnabled(pc, name, true)
		return plugins.Approve(pc, e)
	}); err != nil {
		return err
	}
	// An offer made under the name before the folder came has lost its place.
	s.Answer.Pairs.DropPending(name)
	return s.startPlugin(e)
}

func (s *Library[C]) RestartPlugin(name string) error {
	defer s.Peers.Hold(name)()
	s.StopPlugin(name)
	e, ok := s.Effective(name)
	switch {
	case ok && e.Refused != "":
		return errors.New(e.Refused)
	case !ok || !e.Contract2():
		return ErrNotInstalled
	case s.O.Plugins.Withdrawn(name):
		return errWithdrawn
	case !e.Enabled:
		return nil
	}
	return s.RunPlugin(e)
}

func (s *Library[C]) DisablePlugin(name string) error {
	defer s.Peers.Hold(name)()
	return s.TurnOff(name)
}

// turnOff stops the plugin whatever the file took: the click asked for that
// first. The caller holds it.
func (s *Library[C]) TurnOff(name string) error {
	err := s.WithConfig(func(c *C) error {
		plugins.SetEnabled(s.pluginsOf(c), name, false)
		return nil
	})
	s.PluginsChanged()
	s.StopPlugin(name)
	return err
}

func (s *Library[C]) PluginEnableDialog(w http.ResponseWriter, r *http.Request) {
	e, ok := s.Effective(r.PathValue("name"))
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
	s.RenderTemplate(w, "partials/plugin_enable_dialog.html", data)
}

func (s *Library[C]) pluginEnable(w http.ResponseWriter, r *http.Request, name string) {
	err := s.EnablePlugin(name, r.FormValue("seen"))
	if err == nil {
		logx.Infof("plugins: started %s from %s", name, session.ClientIP(r))
	}
	s.pluginSettled(w, r, name, "enabled", "could not start", err)
}

func (s *Library[C]) PluginRestart(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	err := s.RestartPlugin(name)
	logx.Infof("plugins: restarted %s from %s", name, session.ClientIP(r))
	s.pluginSettled(w, r, name, "restarted", "could not restart", err)
}

func (s *Library[C]) pluginSettled(w http.ResponseWriter, r *http.Request, name, done, failed string, err error) {
	s.RenderPluginRows(w, r, false)
	s.RenderAuthTokensOOB(w, r)
	if err != nil {
		logx.Warnf("plugins: %s %s: %v", name, failed, err)
		shell.WriteActionFlash(w, "err", name+" "+failed+": "+err.Error()+".")
		return
	}
	shell.WriteActionFlash(w, "ok", name+" "+done+".")
}
