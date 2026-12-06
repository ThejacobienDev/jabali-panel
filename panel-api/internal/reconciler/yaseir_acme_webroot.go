package reconciler

import (
	"context"
	"net"
	"net/http"
	"time"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/yaseirdomains"
)

var managedACMEClient = &http.Client{
	Timeout:   3 * time.Second,
	Transport: &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func managedACMEOriginReady(ctx context.Context, publicIP, domain string) bool {
	ip := net.ParseIP(publicIP)
	if ip == nil {
		return false
	}
	return checkManagedACMEVhost(ctx, net.JoinHostPort(ip.String(), "80"), domain)
}

func checkManagedACMEVhost(ctx context.Context, address, domain string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+address+yaseirdomains.ACMEProbePath, nil)
	if err != nil {
		return false
	}
	req.Host = domain
	resp, err := managedACMEClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent && resp.Header.Get(yaseirdomains.ACMEProbeHeader) == domain
}
