package web

import (
	"context"
	"net/http"
	"sync"

	"github.com/monbooru/monbooru/internal/core/db"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	corerelations "github.com/monbooru/monbooru/internal/core/relations"
	coreschedule "github.com/monbooru/monbooru/internal/core/schedule"
	coresearch "github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/webui"
)

// Library serves the pages every library app has, over the shell; an app
// holds it and gives it what is its own through LibraryOptions.
type Library[C any] struct {
	*shell.Server[C]
	o LibraryOptions[C]

	jobs      *jobs.Manager
	global    globalTagState
	eventsMu  sync.Mutex // held by syncEventTypes, so the last config written is the last applied
	set       *coregallery.Set
	sched     *coreschedule.Scheduler
	peers     *plugins.Peers
	downloads downloadList
}

// LibraryOptions are what an app adds to its library pages. Sections is
// required.
type LibraryOptions[C any] struct {
	Sections func(c *C) Sections
	// Reclaim runs at each memory reclaim, before the memory goes back.
	Reclaim func()
	// Base gives every page's data the app's own, as baseData.Extra.
	Base func(r *http.Request) any
	// GridExtra gives the grid page's data the app's own, as
	// galleryData.GridExtra.
	GridExtra func(r *http.Request) any
	// Suggest answers the values of the app's own system: keys, ok false
	// for a key it leaves to the library.
	Suggest func(key, valPrefix string) (rows []webui.SuggestItem, ok bool)
	// Notices are the app's notices on every page: a key that changes with
	// them, and how to send them out of band.
	Notices func() (key string, render func(w http.ResponseWriter))
	// SourceLabels are the tag sources of a gallery with their counts,
	// under ceiling when it is not nil, for the sidebar and the strip.
	SourceLabels func(cx *coregallery.Gallery, ceiling *Ceiling) any
	// LinkedImages maps the external links a note names to the images
	// they come from.
	LinkedImages func(d *db.DB, urls []string) map[string]int64
	// GalleryRenaming runs before a gallery is renamed from the settings;
	// what it returns runs once the rename is done, and gives the notes the
	// flash adds.
	GalleryRenaming func(oldName, newName string) (renamed func(ctx context.Context) string)
	// RedrawThumbs draws every thumbnail of cx again, after an import
	// wiped them.
	RedrawThumbs func(ctx context.Context, cx *coregallery.Gallery, progress func(processed, total int)) (rebuilt, failed, total int, err error)
	// General reads the app's own fields of the General form into c; what
	// it returns runs once the change is saved.
	General func(c *C, r *http.Request) (saved func())
	// EditStatus is the status of an edit the app's own error refused, 0
	// for an error it does not know.
	EditStatus func(err error) int
	// TagPairs says whether pairs are also found by shared tags.
	TagPairs func() bool
	// Source is the search source of a gallery; nil takes its own.
	Source    func(cx *coregallery.Gallery) coresearch.Source
	Plugins   PluginView
	Relations RelationsView
}

// RelationsView is what an app adds to the relations pages.
type RelationsView struct {
	// Counts gives the hub's counts the app's own, as relationsCounts.Extra.
	Counts func(cx *coregallery.Gallery, ceiling *Ceiling) any
	// QueueLabels name the pair sources the app queues, listed before the
	// library's.
	QueueLabels []QueueLabel
	// OwnToCopy says which duplicate groups have the app's own to copy
	// onto their original.
	OwnToCopy func(svc *corerelations.Service, groupIDs []int64) (map[int64]bool, error)
}

// QueueLabel names a pair source on the relations hub.
type QueueLabel struct{ Source, Label string }

// PluginView is what the pages show of the plugin host.
type PluginView struct {
	Nav     func() []pluginNavEntry
	States  func() footerStates
	Sorts   func(sort string) []pluginSort
	Slots   func(r *http.Request, at plugins.Place, slots ...string) pluginSlotView
	Notices func(w http.ResponseWriter, r *http.Request) []plugins.Notice
	Ready   func() []string
	// Resend gives each plugin its settings again, after a gallery rename.
	Resend func()
}

// Sections points into an app's settings at the library's own sections.
// Galleries is a copy: the gallery set writes the list through its host.
type Sections struct {
	DefaultGallery *string
	Galleries      []coregallery.GalleryEntry
	Paths          *coregallery.PathsConfig
	Gallery        *coregallery.GalleryConfig
	UI             *coregallery.UIConfig
	// EventsRead is the day a client last read the events.
	EventsRead *string
	// Plugins is the plugin host's view of the same settings.
	Plugins plugins.Conf
}

func NewLibrary[C any](sh *shell.Server[C], jobManager *jobs.Manager, o LibraryOptions[C]) *Library[C] {
	return &Library[C]{Server: sh, o: o, jobs: jobManager}
}

// conf is the library's part of the running settings, never to be written.
func (s *Library[C]) conf() Sections { return s.o.Sections(s.Conf.Current()) }
