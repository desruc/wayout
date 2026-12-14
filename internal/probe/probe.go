package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/desruc/wayout/internal/config"
)

const (
	cacheDuration         = 5 * time.Minute
	defaultAttemptTimeout = 10 * time.Second
	dialTimeout           = 5 * time.Second
	userAgent             = "curl/8.7.1"
	longestAnswerLength   = 64
)

type Verdict int

const (
	VerdictNotVerified Verdict = iota + 1
	VerdictProxy
	VerdictNotProxy
)

type Protocol string

const (
	ProtocolHTTP   Protocol = "http"
	ProtocolSOCKS5 Protocol = "socks5"
)

type Result struct {
	Verdict  Verdict
	Protocol Protocol
	ExitIP   netip.Addr
}

type Prober struct {
	enabled        bool
	providerURLs   []*url.URL
	rootCAs        *x509.CertPool
	attemptTimeout time.Duration
	now            func() time.Time

	mutex         sync.Mutex
	cachedResults map[netip.AddrPort]cachedResult
}

func NewProber(settings config.Config) (*Prober, error) {
	if settings.ProxyProbe && len(settings.IPProvidersTunnel) == 0 {
		return nil, errors.New("proxy probing is on but there are no tunnel IP providers to probe with")
	}
	return &Prober{
		enabled:        settings.ProxyProbe,
		providerURLs:   settings.IPProvidersTunnel,
		attemptTimeout: defaultAttemptTimeout,
		now:            time.Now,
		cachedResults:  map[netip.AddrPort]cachedResult{},
	}, nil
}

func (prober *Prober) Probe(ctx context.Context, endpoint netip.AddrPort) (Result, error) {
	if !prober.enabled {
		return Result{Verdict: VerdictNotVerified}, nil
	}

	prober.mutex.Lock()
	cached, found := prober.cachedResults[endpoint]
	prober.mutex.Unlock()
	if found && prober.now().Before(cached.expiresAt) {
		return cached.result, nil
	}

	result := prober.probeUncached(ctx, endpoint)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	now := prober.now()
	prober.mutex.Lock()
	defer prober.mutex.Unlock()
	maps.DeleteFunc(prober.cachedResults, func(_ netip.AddrPort, cached cachedResult) bool {
		return !now.Before(cached.expiresAt)
	})
	prober.cachedResults[endpoint] = cachedResult{result: result, expiresAt: now.Add(cacheDuration)}
	return result, nil
}

type cachedResult struct {
	result    Result
	expiresAt time.Time
}

func (prober *Prober) probeUncached(ctx context.Context, endpoint netip.AddrPort) Result {
	providerURL := prober.providerURLs[rand.IntN(len(prober.providerURLs))]
	for _, protocol := range []Protocol{ProtocolHTTP, ProtocolSOCKS5} {
		exitIP, err := prober.fetchExitIP(ctx, protocol, endpoint, providerURL)
		if err == nil {
			return Result{Verdict: VerdictProxy, Protocol: protocol, ExitIP: exitIP}
		}
	}
	return Result{Verdict: VerdictNotProxy}
}

func (prober *Prober) fetchExitIP(ctx context.Context, protocol Protocol, endpoint netip.AddrPort, providerURL *url.URL) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, prober.attemptTimeout)
	defer cancel()

	proxyURL := &url.URL{Scheme: string(protocol), Host: endpoint.String()}
	transport := &http.Transport{
		Proxy:              http.ProxyURL(proxyURL),
		DialContext:        (&net.Dialer{Timeout: dialTimeout}).DialContext,
		ProxyConnectHeader: http.Header{"User-Agent": {userAgent}},
		TLSClientConfig:    &tls.Config{RootCAs: prober.rootCAs},
		DisableCompression: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, providerURL.String(), nil)
	if err != nil {
		return netip.Addr{}, err
	}
	request.Header = http.Header{"User-Agent": {userAgent}, "Accept": {"*/*"}}

	response, err := client.Do(request)
	if err != nil {
		return netip.Addr{}, err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("provider answered %s", response.Status)
	}
	answer, err := io.ReadAll(io.LimitReader(response.Body, longestAnswerLength))
	if err != nil {
		return netip.Addr{}, err
	}
	exitIP, err := netip.ParseAddr(strings.TrimSpace(string(answer)))
	if err != nil {
		return netip.Addr{}, errors.New("provider's answer is not an IP address")
	}
	return exitIP.Unmap(), nil
}
