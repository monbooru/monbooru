package library

import (
	"context"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/gallery"
)

// Placement is where a move or a rename sends images: a nil Folder leaves
// each in its own, a nil nameTmpl its name.
type Placement struct {
	Folder               *string
	folderTmpl, nameTmpl *gallery.NameTemplate
	name                 string
}

// ParsePlacement reads folder and name, each a template; a batch takes {n}
// and numbers a name that has no token.
func ParsePlacement(folder *string, name string, batch bool) (Placement, error) {
	p := Placement{name: strings.TrimSpace(name)}
	var err error
	folderScope := gallery.ScopeMove
	if batch {
		folderScope = gallery.ScopeMoveBatch
		p.nameTmpl, err = gallery.ParseBatchRenameTemplate(p.name)
	} else {
		p.nameTmpl, err = gallery.ParseNameTemplate(p.name, gallery.ScopeRename)
	}
	if folder == nil {
		return p, err
	}
	dir := strings.TrimSpace(*folder)
	tmpl, folderErr := gallery.ParseNameTemplate(dir, folderScope)
	if folderErr != nil {
		return p, folderErr
	}
	p.Folder, p.folderTmpl = &dir, tmpl
	return p, err
}

func (p Placement) Renames() bool { return p.nameTmpl != nil }

// CheckFolder refuses a folder outside the gallery; one with a token is
// checked as each image's is rendered.
func (p Placement) CheckFolder(b *gallery.Boundary) error {
	if p.Folder == nil || p.folderTmpl.HasTokens() {
		return nil
	}
	_, err := b.ResolveSubdir(*p.Folder)
	return err
}

// Destination renders p for image id, the i-th of total; nil leaves that
// half alone.
func (cx *Gallery) Destination(ctx context.Context, p Placement, i, total int, id int64) (folder, name *string, err error) {
	if p.Folder != nil {
		dir, err := cx.renderName(ctx, p.folderTmpl, *p.Folder, i, total, id)
		if err != nil {
			return nil, nil, err
		}
		folder = &dir
	}
	if p.nameTmpl != nil {
		base, err := cx.renderName(ctx, p.nameTmpl, p.name, i, total, id)
		if err != nil {
			return nil, nil, err
		}
		name = &base
	}
	return folder, name, nil
}

func (cx *Gallery) renderName(ctx context.Context, tmpl *gallery.NameTemplate, literal string, i, total int, id int64) (string, error) {
	if !tmpl.HasTokens() {
		return literal, nil
	}
	facts, err := cx.NameFacts(ctx, id, 0, tmpl)
	if err != nil {
		return "", err
	}
	facts.N, facts.NWidth = i+1, max(len(strconv.Itoa(total)), 2)
	return tmpl.Render(facts)
}
