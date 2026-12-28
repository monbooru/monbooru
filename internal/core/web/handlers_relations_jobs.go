package web

import (
	"fmt"
	"net/http"

	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

func (s *Library[C]) ResetSkippedPost(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.RelationsForm(w, r)
	if !ok {
		return
	}
	n, err := cx.RelationsSvc.ResetSkipped(r.Context())
	if err != nil {
		logx.Warnf("reset skipped: %v", err)
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	shell.WriteInlineFlash(w, "ok", fmt.Sprintf("Reset %d skipped pair%s.", n, webui.Plural(int(n), "", "s")))
}
