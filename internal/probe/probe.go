package probe

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/ipecho"
)

const (
	cacheDuration            = 5 * time.Minute
	notVerifiedCacheDuration = time.Minute
	defaultAttemptTimeout    = 10 * time.Second
)

type Verdict int

const (
	VerdictNotVerified Verdict = iota + 1
	VerdictProxy
	VerdictProxyNeedsPassword
	VerdictProxyCheckFailed
	VerdictNotProxy
)

func (verdict Verdict) MarshalText() ([]byte, error) {
	switch verdict {
	case VerdictNotVerified:
		return []byte("not_verified"), nil
	case VerdictProxy:
		return []byte("proxy"), nil
	case VerdictProxyNeedsPassword:
		return []byte("proxy_needs_password"), nil
	case VerdictProxyCheckFailed:
		return []byte("proxy_check_failed"), nil
	case VerdictNotProxy:
		return []byte("not_proxy"), nil
	default:
		return nil, fmt.Errorf("unknown probe verdict %d", int(verdict))
	}
}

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

	resultCacheDuration := cacheDuration
	if result.Verdict == VerdictNotVerified {
		resultCacheDuration = notVerifiedCacheDuration
	}
	now := prober.now()
	prober.mutex.Lock()
	defer prober.mutex.Unlock()
	maps.DeleteFunc(prober.cachedResults, func(_ netip.AddrPort, cached cachedResult) bool {
		return !now.Before(cached.expiresAt)
	})
	prober.cachedResults[endpoint] = cachedResult{result: result, expiresAt: now.Add(resultCacheDuration)}
	return result, nil
}

type cachedResult struct {
	result    Result
	expiresAt time.Time
}

func (prober *Prober) probeUncached(ctx context.Context, endpoint netip.AddrPort) Result {
	providerURL := prober.providerURLs[rand.IntN(len(prober.providerURLs))]
	httpResult := prober.probeHTTP(ctx, endpoint, providerURL)
	if httpResult.Verdict != VerdictNotProxy && httpResult.Verdict != VerdictNotVerified {
		return httpResult
	}
	if socksResult := prober.probeSOCKS5(ctx, endpoint, providerURL); socksResult.Verdict != VerdictNotProxy {
		return socksResult
	}
	return httpResult
}

func (prober *Prober) probeHTTP(ctx context.Context, endpoint netip.AddrPort, providerURL *url.URL) Result {
	var connectStatus atomic.Int64
	var tunnelAccepted atomic.Bool
	transport := prober.newTransport(ProtocolHTTP, endpoint)
	transport.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, connectResponse *http.Response) error {
		connectStatus.Store(int64(connectResponse.StatusCode))
		tunnelAccepted.Store(acceptsTunnel(connectResponse))
		return nil
	}

	answer, timedOut := prober.fetch(ctx, transport, providerURL)
	switch {
	case answer.Address.IsValid():
		return Result{Verdict: VerdictProxy, Protocol: ProtocolHTTP, ExitIP: answer.Address}
	case connectStatus.Load() == http.StatusProxyAuthRequired || answer.Status == http.StatusProxyAuthRequired:
		return Result{Verdict: VerdictProxyNeedsPassword, Protocol: ProtocolHTTP}
	case tunnelAccepted.Load(), providerURL.Scheme == "https" && answer.Status != 0:
		return Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP}
	case slices.Contains([]int64{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}, connectStatus.Load()):
		return Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP}
	case timedOut && connectStatus.Load() == 0 && answer.Status == 0:
		return Result{Verdict: VerdictNotVerified}
	default:
		return Result{Verdict: VerdictNotProxy}
	}
}

func acceptsTunnel(connectResponse *http.Response) bool {
	return connectResponse.StatusCode == http.StatusOK &&
		len(connectResponse.TransferEncoding) == 0 &&
		connectResponse.Header.Get("Content-Length") == "" &&
		connectResponse.Header.Get("Content-Type") == ""
}

func (prober *Prober) probeSOCKS5(ctx context.Context, endpoint netip.AddrPort, providerURL *url.URL) Result {
	greetingReply := &firstBytesRecorder{limit: 2}
	transport := prober.newTransport(ProtocolSOCKS5, endpoint)
	dialContext := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		connection, err := dialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &recordingConnection{Conn: connection, recorder: greetingReply}, nil
	}

	answer, _ := prober.fetch(ctx, transport, providerURL)
	reply := greetingReply.recorded()
	switch {
	case answer.Address.IsValid():
		return Result{Verdict: VerdictProxy, Protocol: ProtocolSOCKS5, ExitIP: answer.Address}
	case len(reply) < 2 || reply[0] != 5:
		return Result{Verdict: VerdictNotProxy}
	case reply[1] != 0:
		return Result{Verdict: VerdictProxyNeedsPassword, Protocol: ProtocolSOCKS5}
	default:
		return Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolSOCKS5}
	}
}

func (prober *Prober) newTransport(protocol Protocol, endpoint netip.AddrPort) *http.Transport {
	return ipecho.NewProxyTransport(&url.URL{Scheme: string(protocol), Host: endpoint.String()}, prober.rootCAs)
}

func (prober *Prober) fetch(ctx context.Context, transport *http.Transport, providerURL *url.URL) (answer ipecho.Answer, timedOut bool) {
	ctx, cancel := context.WithTimeout(ctx, prober.attemptTimeout)
	defer cancel()
	answer = ipecho.Fetch(ctx, transport, providerURL)
	return answer, errors.Is(ctx.Err(), context.DeadlineExceeded)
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
