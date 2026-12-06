package yaseirdomains

import "regexp"

const (
	ACMEProbePath   = "/.well-known/acme-challenge/ypanel-vhost-ready"
	ACMEProbeHeader = "X-YPanel-ACME-Vhost"
)

var site = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.sites\.yaseir\.site$`)

func ManagedSite(domain string) bool {
	return site.MatchString(domain)
}
