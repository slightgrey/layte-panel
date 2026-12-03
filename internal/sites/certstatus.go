package sites

import (
	"path"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/templates"
)

// ExpiringSoon: certbot renews 30 days before expiry, so anything under 21
// days means renewal is failing.
const ExpiringSoon = 21 * 24 * time.Hour

// Certificate states.
const (
	CertOK       = "ok"
	CertExpiring = "expiring"
	CertExpired  = "expired"
)

// CertStatus is a certificate with its expiry state and the site using it.
type CertStatus struct {
	actions.Certificate
	DaysLeft int    `json:"days_left"`
	State    string `json:"state"` // ok | expiring | expired
	SiteID   int64  `json:"site_id,omitempty"`
	Domain   string `json:"site_domain,omitempty"`
}

// CertStatuses adds the expiry state to each certificate (from ssl.list) and
// links it to its site: Layte certs by name, imported sites by the cert
// path their vhost uses.
func CertStatuses(certs []actions.Certificate, sites []store.Site, now time.Time) []CertStatus {
	byName := map[string]store.Site{}
	for _, site := range sites {
		if site.LayteConfigs() {
			byName[templates.CertName(site.Domain)] = site
		}
		if !site.Managed && site.CertPath != "" {
			byName[path.Base(path.Dir(site.CertPath))] = site
		}
	}
	out := make([]CertStatus, 0, len(certs))
	for _, c := range certs {
		cs := CertStatus{Certificate: c, DaysLeft: int(c.NotAfter.Sub(now).Hours() / 24), State: CertOK}
		switch left := c.NotAfter.Sub(now); {
		case left <= 0:
			cs.State = CertExpired
		case left < ExpiringSoon:
			cs.State = CertExpiring
		}
		if site, ok := byName[c.Name]; ok {
			cs.SiteID, cs.Domain = site.ID, site.Domain
		}
		out = append(out, cs)
	}
	return out
}
