package web

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
)

func groupOrdered[T, G any](items []T, skip func(T) bool, key func(T) string, newGroup func(T) *G, add func(*G, T)) []G {
	order := []string{}
	groups := map[string]*G{}
	for _, t := range items {
		if skip != nil && skip(t) {
			continue
		}
		k := key(t)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
			groups[k] = newGroup(t)
		}
		add(groups[k], t)
	}
	out := make([]G, 0, len(order))
	for _, k := range order {
		out = append(out, *groups[k])
	}
	return out
}

type tagGroup struct {
	Name  string
	Color string
	Tags  []tags.Tag
}

// Long enough that a paused browse skips the rebuild, short enough that a
// finished one frees the memory.
const idleIndexReleaseAfter = 30 * time.Minute

// The short tick hands a job's peak working set back when the job ends,
// not at the next interval.
const (
	reclaimTick     = 30 * time.Second
	reclaimInterval = 5 * time.Minute
)

func reclaimDue(jobEnded bool, since time.Duration) bool { return jobEnded || since >= reclaimInterval }

func (s *Library[C]) RunMemoryReclaim() {
	ticker := time.NewTicker(reclaimTick)
	defer ticker.Stop()
	last := time.Now()
	seen := s.Jobs.Finished()
	for {
		select {
		case <-ticker.C:
			if s.Jobs.IsRunning() {
				continue
			}
			ended := s.Jobs.Finished()
			if !reclaimDue(ended != seen, time.Since(last)) {
				continue
			}
			seen, last = ended, time.Now()
			ctxs := s.AllContexts()
			for _, cx := range ctxs {
				dropped, err := cx.ReleaseIdle(idleIndexReleaseAfter)
				if dropped {
					logx.Debugf("memory reclaim %q: dropped idle indexes", cx.Name)
				}
				switch {
				case errors.Is(err, db.ErrPoolBusy):
					logx.Debugf("memory reclaim %q: %v", cx.Name, err)
				case err != nil:
					logx.Warnf("memory reclaim %q: %v", cx.Name, err)
				}
			}
			if s.O.Reclaim != nil {
				s.O.Reclaim()
			}
			debug.FreeOSMemory()
		case <-s.Done():
			return
		}
	}
}

func (s *Library[C]) ActiveGallery() string { return s.Set.ActiveName() }

func (s *Library[C]) Active() *gallery.Gallery { return s.Set.Active() }

// get answers a member an import or a refused rename closed and could not
// reopen as it does an unknown name.
func (s *Library[C]) Get(name string) *gallery.Gallery {
	if cx := s.Set.Get(name); cx != nil && !cx.Closed() {
		return cx
	}
	return nil
}

// readLock holds the set's read lock over a read route. A write route takes
// the write lock itself; a free one must not keep a gallery context across
// a window a mutation could close it in.
func (s *Library[C]) ReadLock(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.Set.RLock()
		defer s.Set.RUnlock()
		if s.PageGalleryStale(w, r, s.ActiveGallery()) {
			return
		}
		h(w, r)
	}
}

func (s *Library[C]) Background(name string) gallery.Background {
	watch, maxMB := s.watcherSettings()
	return gallery.Background{Watch: watch, MaxFileSizeMB: maxMB, Naming: s.IngestNaming(name)}
}

func (s *Library[C]) AllContexts() []*gallery.Gallery {
	return slices.DeleteFunc(s.Set.All(), (*gallery.Gallery).Closed)
}

func (s *Library[C]) ApiResolver(name string) (*gallery.Gallery, bool) {
	if name == "" {
		cx := s.Active()
		return cx, cx != nil
	}
	cx := s.Get(name)
	return cx, cx != nil
}

type ratingLevel struct {
	Value string
	Label string
}

func ratingFooterLevels() []ratingLevel {
	names := db.RatingLevels()
	levels := make([]ratingLevel, len(names))
	for i, name := range names {
		levels[i] = ratingLevel{Value: name, Label: name}
	}
	levels[0].Label = "sfw"
	return levels
}

type BaseData struct {
	shell.Page
	Degraded         bool
	ActiveGallery    string
	GalleryHeader    string
	ConfirmMuted     string
	Galleries        []gallery.GalleryEntry
	VisibleCount     int
	InboxCount       int
	TagCount         int
	CollectionsCount int
	InboxNavActive   bool
	HiddenByCeiling  int
	RatingLevels     []ratingLevel
	ActiveRating     string
	PluginNav        []pluginNavEntry
	FooterStates     FooterStates
	// NoticesKey changes with the app's notices, from LibraryOptions.Notices.
	NoticesKey string
	// Extra is the app's own, from LibraryOptions.Base.
	Extra any
}

// cookie names a key the library keeps in the browser: the app's name,
// then key.
func (s *Library[C]) cookie(key string) string { return s.App() + "_" + key }

func (s *Library[C]) SidebarCollapsed(r *http.Request) bool {
	return shell.SidebarCollapsed(r, s.App())
}

// main.js writes it: each key encoded once and comma-joined behind a
// leading comma. A value with no comma of its own was encoded twice and
// reads once more.
const folderKey = "folders"

func (s *Library[C]) FolderCookieKeys(r *http.Request) map[string]bool {
	raw := session.FromCookie(r, s.cookie(folderKey))
	if lower := strings.ToLower(raw); !strings.Contains(raw, ",") && (strings.Contains(lower, "%2c") || strings.Contains(lower, "%25")) {
		var err error
		if raw, err = url.PathUnescape(raw); err != nil {
			return nil
		}
	}
	keys := map[string]bool{}
	for _, k := range strings.Split(raw, ",") {
		key, err := url.PathUnescape(k)
		if err != nil {
			return nil
		}
		if key != "" {
			keys[key] = true
		}
	}
	return keys
}

func (s *Library[C]) Base(r *http.Request, nav, title string) BaseData {
	cx := s.Active()
	degraded := false
	visible, inbox, tagCount, collectionsCount := 0, 0, 0, 0
	if cx != nil {
		degraded = cx.Degraded
		visible, _ = cx.VisibleCount()
		// Ceiling-aware: every surface showing it promises the count a
		// click will match.
		inbox, _ = cx.InboxCountUnder(s.ResolveCeiling(r, cx))
		tagCount, _ = cx.TagCount()
		collectionsCount, _ = cx.CollectionsCount()
	}
	inboxNavActive := inboxFilterActive(search.Parse(r.URL.Query().Get("q")))
	galleries := s.Galleries()
	footerLevels := ratingFooterLevels()
	active := cmp.Or(s.ReadRatingCookie(r), footerLevels[len(footerLevels)-1].Value)
	b := BaseData{
		Page:             s.Page(r, nav, title),
		Degraded:         degraded,
		ActiveGallery:    s.ActiveGallery(),
		GalleryHeader:    s.O.GalleryHeader,
		ConfirmMuted:     s.confirmMuted(),
		Galleries:        galleries,
		VisibleCount:     visible,
		InboxCount:       inbox,
		TagCount:         tagCount,
		CollectionsCount: collectionsCount,
		InboxNavActive:   inboxNavActive,
		RatingLevels:     footerLevels,
		ActiveRating:     active,
		PluginNav:        s.pluginNav(),
		FooterStates:     s.footerStates(),
	}
	if s.O.Notices != nil {
		b.NoticesKey, _ = s.O.Notices()
	}
	if s.O.Base != nil {
		b.Extra = s.O.Base(r)
	}
	return b
}

var thumbnailNameRe = regexp.MustCompile(`^\d+(?:_hover\.webp|\.jpg)$`)

// The gallery is in the URL so a switch cannot show another gallery's
// cached preview.
func (s *Library[C]) ServeThumbnail(w http.ResponseWriter, r *http.Request) {
	file := filepath.Base(r.PathValue("file"))
	if !thumbnailNameRe.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	cx := s.Get(r.PathValue("gallery"))
	if cx == nil {
		http.NotFound(w, r)
		return
	}
	fullPath := filepath.Join(cx.ThumbnailsPath, file)
	// 204, not 404: the img onerror still fires, and the console logs no
	// error per card.
	if _, err := os.Stat(fullPath); os.IsNotExist(err) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// SQLite reuses the highest id once its row is deleted, so a
	// thumbnail URL can come back with new bytes.
	httpx.SetFileETag(w, r.PathValue("gallery")+"-"+file, fullPath)
	http.ServeFile(w, r, fullPath)
}

const thumbSizeKey = "thumb_size"

func (s *Library[C]) ThumbSize(r *http.Request) string {
	switch v := session.FromCookie(r, s.cookie(thumbSizeKey)); v {
	case "s", "l":
		return v
	}
	return "m"
}

const pageSizeKey = "page_size"

var PageSizeOptions = []int{20, 40, 60, 100, 250, 500}

// The cookie is client-writable, and the query budgets cover only the
// offered sizes.
func (s *Library[C]) PageSizeOverride(r *http.Request) int {
	n, err := strconv.Atoi(session.FromCookie(r, s.cookie(pageSizeKey)))
	if err != nil || !slices.Contains(PageSizeOptions, n) {
		return 0
	}
	return n
}

func (s *Library[C]) PageSize(r *http.Request) int {
	if n := s.PageSizeOverride(r); n > 0 {
		return n
	}
	return s.conf().UI.PageSize
}

func (s *Library[C]) thumbnailFit() string { return s.conf().UI.ThumbnailFit }

func (s *Library[C]) MaxFileSizeMB() int { return s.conf().Gallery.MaxFileSizeMB }

// One snapshot for both, so a save cannot land between them.
func (s *Library[C]) watcherSettings() (bool, int) {
	g := s.conf().Gallery
	return g.WatchEnabled, g.MaxFileSizeMB
}

func (s *Library[C]) DefaultGallery() string { return *s.conf().DefaultGallery }

func (s *Library[C]) Galleries() []gallery.GalleryEntry { return s.conf().Galleries }

// The set's read lock is released before the first byte: a switch queued
// behind a long stream would stall every request after it.
func (s *Library[C]) ServeAfterLockedStart(w http.ResponseWriter, r *http.Request, plan func() (string, bool)) {
	path, ok := func() (string, bool) {
		s.Set.RLock()
		defer s.Set.RUnlock()
		if s.PageGalleryStale(w, r, s.ActiveGallery()) {
			return "", false
		}
		return plan()
	}()
	if ok {
		http.ServeFile(w, r, path)
	}
}
