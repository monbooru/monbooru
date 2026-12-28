package peer

import (
	"slices"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire"
)

// A worker pairs as monworker with its name as the label; its token
// carries no scope: it lets the worker remove its own pairing and nothing
// else.
func WorkerKey(label string) string { return link.Key(monwire.AppMonworker, label) }

func WorkerLabel(paired string) (string, bool) { return link.Label(monwire.AppMonworker, paired) }

func grantWorker(c *config.Config, req link.Offer, url string) {
	name := req.Name()
	w := config.WorkerConfig{Name: name, URL: url, Token: req.PeerToken}
	if old := FindWorker(c, name); old != nil {
		w.OnDemand, w.GatewayToken = old.OnDemand, old.GatewayToken
		*old = w
		return
	}
	c.Workers = append(c.Workers, w)
}

func FindWorker(c *config.Config, name string) *config.WorkerConfig {
	i := slices.IndexFunc(c.Workers, func(w config.WorkerConfig) bool { return w.Name == name })
	if i < 0 {
		return nil
	}
	return &c.Workers[i]
}

// AddedByAddress is whether name is listed by Add a worker, which no pairing
// under that name may replace.
func AddedByAddress(c *config.Config, name string) bool {
	w := FindWorker(c, name)
	return w != nil && w.Manual
}
