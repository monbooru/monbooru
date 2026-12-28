package plugins

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/plugin"
)

func (p *Peers) MountProxy(r *http.Request, name string, target *url.URL, base, token, mount string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport: link.Direct,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, mount)
			pr.Out.URL.RawPath = strings.TrimPrefix(pr.In.URL.EscapedPath(), mount)
			pr.SetURL(target)
			pr.SetXForwarded()
			// The secret the peer minted at pairing is what tells it the
			// call is ours.
			pr.Out.Header.Set("Authorization", "Bearer "+token)
			pr.Out.Header.Set(Host().Header(plugin.HeaderPluginBase), mount)
			// The browser's own word on it counts for nothing.
			pr.Out.Header.Del(CeilingHeader())
			if level, ok := pr.In.Context().Value(ceilingKey{}).(string); ok {
				pr.Out.Header.Set(CeilingHeader(), level)
			}
			// Its rights are its token's, not the operator's session.
			pr.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(resp *http.Response) error {
			relocateToMount(resp, base, mount)
			// Its pages share the app's origin: no cookie of it, and no
			// worker on paths beyond the mount.
			resp.Header.Del("Set-Cookie")
			resp.Header.Del("Service-Worker-Allowed")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			// A browser that went away cancels the outbound call too.
			if req.Context().Err() == nil {
				if Refused(err) {
					p.MarkDown(name)
				}
				logx.Warnf("plugin %s: serving %s: %v", name, r.URL.Path, p.MaskError(name, err))
			}
			http.Error(w, "plugin "+name+" did not answer", http.StatusBadGateway)
		},
	}
}

func relocateToMount(resp *http.Response, base, mount string) {
	loc := resp.Header.Get("Location")
	switch {
	case loc == "":
	case strings.HasPrefix(loc, base):
		resp.Header.Set("Location", mount+strings.TrimPrefix(loc, base))
	case strings.HasPrefix(loc, "/"):
		resp.Header.Set("Location", mount+loc)
	}
}
