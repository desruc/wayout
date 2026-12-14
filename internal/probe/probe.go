package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	VerdictNotProbed Verdict = iota + 1
	VerdictProxy
	VerdictProxyNeedsPassword
	VerdictProxyCheckFailed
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
		return Result{Verdict: VerdictNotProbed}, nil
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
	if result := prober.probeHTTP(ctx, endpoint, providerURL); result.Verdict != VerdictNotProxy {
		return result
	}
	return prober.probeSOCKS5(ctx, endpoint, providerURL)
}

func (prober *Prober) probeHTTP(ctx context.Context, endpoint netip.AddrPort, providerURL *url.URL) Result {
	var connectStatus atomic.Int64
	transport := prober.newTransport(ProtocolHTTP, endpoint)
	transport.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, connectResponse *http.Response) error {
		connectStatus.Store(int64(connectResponse.StatusCode))
		return nil
	}

	answer := prober.fetch(ctx, transport, providerURL)
	switch {
	case answer.exitIP.IsValid():
		return Result{Verdict: VerdictProxy, Protocol: ProtocolHTTP, ExitIP: answer.exitIP}
	case connectStatus.Load() == http.StatusProxyAuthRequired || answer.status == http.StatusProxyAuthRequired:
		return Result{Verdict: VerdictProxyNeedsPassword, Protocol: ProtocolHTTP}
	case providerURL.Scheme == "https" && answer.status != 0:
		return Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP}
	case slices.Contains([]int64{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}, connectStatus.Load()):
		return Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP}
	default:
		return Result{Verdict: VerdictNotProxy}
	}
}

func (prober *Prober) probeSOCKS5(ctx context.Context, endpoint netip.AddrPort, providerURL *url.URL) Result {
	greetingReply := &firstBytesRecorder{limit: 2}
	transport := prober.newTransport(ProtocolSOCKS5, endpoint)
	dialer := &net.Dialer{Timeout: dialTimeout}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		connection, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &recordingConnection{Conn: connection, recorder: greetingReply}, nil
	}

	answer := prober.fetch(ctx, transport, providerURL)
	reply := greetingReply.recorded()
	switch {
	case answer.exitIP.IsValid():
		return Result{Verdict: VerdictProxy, Protocol: ProtocolSOCKS5, ExitIP: answer.exitIP}
	case len(reply) < 2 || reply[0] != 5:
		return Result{Verdict: VerdictNotProxy}
	case reply[1] != 0:
		return Result{Verdict: VerdictProxyNeedsPassword, Protocol: ProtocolSOCKS5}
	default:
		return Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolSOCKS5}
	}
}

func (prober *Prober) newTransport(protocol Protocol, endpoint netip.AddrPort) *http.Transport {
	return &http.Transport{
		Proxy:              http.ProxyURL(&url.URL{Scheme: string(protocol), Host: endpoint.String()}),
		DialContext:        (&net.Dialer{Timeout: dialTimeout}).DialContext,
		ProxyConnectHeader: http.Header{"User-Agent": {userAgent}},
		TLSClientConfig:    &tls.Config{RootCAs: prober.rootCAs},
		DisableCompression: true,
	}
}

type providerAnswer struct {
	status int
	exitIP netip.Addr
}

func (prober *Prober) fetch(ctx context.Context, transport *http.Transport, providerURL *url.URL) providerAnswer {
	ctx, cancel := context.WithTimeout(ctx, prober.attemptTimeout)
	defer cancel()
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, providerURL.String(), nil)
	if err != nil {
		return providerAnswer{}
	}
	request.Header = http.Header{"User-Agent": {userAgent}, "Accept": {"*/*"}}

	response, err := client.Do(request)
	if err != nil {
		return providerAnswer{}
	}
	defer func() { _ = response.Body.Close() }()

	answer := providerAnswer{status: response.StatusCode}
	if response.StatusCode != http.StatusOK {
		return answer
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, longestAnswerLength))
	if err != nil {
		return answer
	}
	if exitIP, err := netip.ParseAddr(strings.TrimSpace(string(body))); err == nil {
		answer.exitIP = exitIP.Unmap()
	}
	return answer
}

type firstBytesRecorder struct {
	limit int
	mutex sync.Mutex
	bytes []byte
}

func (recorder *firstBytesRecorder) record(received []byte) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	remaining := recorder.limit - len(recorder.bytes)
	recorder.bytes = append(recorder.bytes, received[:min(remaining, len(received))]...)
}

func (recorder *firstBytesRecorder) recorded() []byte {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	return slices.Clone(recorder.bytes)
}

type recordingConnection struct {
	net.Conn
	recorder *firstBytesRecorder
}

func (connection *recordingConnection) Read(buffer []byte) (int, error) {
	readCount, err := connection.Conn.Read(buffer)
	connection.recorder.record(buffer[:readCount])
	return readCount, err
}
