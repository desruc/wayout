package probe

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/config"
)

var exitIP = netip.MustParseAddr("203.0.113.7")

func TestProbeFindsHTTPProxy(t *testing.T) {
	wantHeader := http.Header{"User-Agent": {"curl/8.7.1"}, "Accept": {"*/*"}}

	t.Run("https provider through CONNECT", func(t *testing.T) {
		provider := startFakeProvider(t, "https", answerExitIP)
		proxy := startFakeHTTPProxy(t, provider.address(), 0)
		prober := newTestProber(t, provider)

		result, err := prober.Probe(context.Background(), proxy.endpoint())
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if want := (Result{Verdict: VerdictProxy, Protocol: ProtocolHTTP, ExitIP: exitIP}); result != want {
			t.Errorf("Probe = %+v, want %+v", result, want)
		}

		proxyRequests := proxy.recordedRequests()
		wantProxyRequests := []recordedRequest{{
			method: http.MethodConnect,
			target: provider.hostAndPort(),
			header: http.Header{"User-Agent": {"curl/8.7.1"}},
		}}
		if !reflect.DeepEqual(proxyRequests, wantProxyRequests) {
			t.Errorf("proxy received %+v, want %+v", proxyRequests, wantProxyRequests)
		}
		if providerHeaders := provider.recordedHeaders(); !reflect.DeepEqual(providerHeaders, []http.Header{wantHeader}) {
			t.Errorf("provider received headers %v, want %v", providerHeaders, []http.Header{wantHeader})
		}
	})

	t.Run("http provider through an absolute-form GET", func(t *testing.T) {
		provider := startFakeProvider(t, "http", answerExitIP)
		proxy := startFakeHTTPProxy(t, provider.address(), 0)
		prober := newTestProber(t, provider)

		result, err := prober.Probe(context.Background(), proxy.endpoint())
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if want := (Result{Verdict: VerdictProxy, Protocol: ProtocolHTTP, ExitIP: exitIP}); result != want {
			t.Errorf("Probe = %+v, want %+v", result, want)
		}

		proxyRequests := proxy.recordedRequests()
		wantProxyRequests := []recordedRequest{{
			method: http.MethodGet,
			target: provider.url().String(),
			header: wantHeader,
		}}
		if !reflect.DeepEqual(proxyRequests, wantProxyRequests) {
			t.Errorf("proxy received %+v, want %+v", proxyRequests, wantProxyRequests)
		}
	})
}

func TestProbeFindsSOCKS5Proxy(t *testing.T) {
	provider := startFakeProvider(t, "https", answerExitIP)
	proxy := startFakeSOCKS5Proxy(t, provider.address(), socksNoAuthentication, socksSucceeded)
	prober := newTestProber(t, provider)

	result, err := prober.Probe(context.Background(), proxy.endpoint())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if want := (Result{Verdict: VerdictProxy, Protocol: ProtocolSOCKS5, ExitIP: exitIP}); result != want {
		t.Errorf("Probe = %+v, want %+v", result, want)
	}
	if targets := proxy.recordedTargets(); !reflect.DeepEqual(targets, []string{provider.hostAndPort()}) {
		t.Errorf("SOCKS5 proxy was asked for %v, want the provider by name, %v", targets, []string{provider.hostAndPort()})
	}
}

func TestProbeFindsNoProxyOnAWebServer(t *testing.T) {
	provider := startFakeProvider(t, "https", answerExitIP)
	webServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, "<html>Web UI</html>")
	}))
	t.Cleanup(webServer.Close)
	prober := newTestProber(t, provider)
	prober.attemptTimeout = 500 * time.Millisecond

	result, err := prober.Probe(context.Background(), netip.MustParseAddrPort(webServer.Listener.Addr().String()))
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if want := (Result{Verdict: VerdictNotProxy}); result != want {
		t.Errorf("Probe = %+v, want %+v", result, want)
	}
	if providerHeaders := provider.recordedHeaders(); len(providerHeaders) != 0 {
		t.Errorf("provider received %d requests, want none", len(providerHeaders))
	}
}

func TestProbeReportsProxyWithoutExitIP(t *testing.T) {
	answerWithoutIP := func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "over capacity", http.StatusServiceUnavailable)
	}
	tests := []struct {
		name          string
		answer        http.HandlerFunc
		startEndpoint func(t *testing.T, providerAddress string) netip.AddrPort
		want          Result
	}{
		{
			name:   "HTTP proxy that needs a password",
			answer: answerExitIP,
			startEndpoint: func(t *testing.T, providerAddress string) netip.AddrPort {
				return startFakeHTTPProxy(t, providerAddress, http.StatusProxyAuthRequired).endpoint()
			},
			want: Result{Verdict: VerdictProxyNeedsPassword, Protocol: ProtocolHTTP},
		},
		{
			name:   "HTTP proxy that can't reach the provider",
			answer: answerExitIP,
			startEndpoint: func(t *testing.T, providerAddress string) netip.AddrPort {
				return startFakeHTTPProxy(t, providerAddress, http.StatusServiceUnavailable).endpoint()
			},
			want: Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP},
		},
		{
			name:   "HTTP proxy to a provider that answers without an IP",
			answer: answerWithoutIP,
			startEndpoint: func(t *testing.T, providerAddress string) netip.AddrPort {
				return startFakeHTTPProxy(t, providerAddress, 0).endpoint()
			},
			want: Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP},
		},
		{
			name:   "SOCKS5 proxy that needs a password",
			answer: answerExitIP,
			startEndpoint: func(t *testing.T, providerAddress string) netip.AddrPort {
				return startFakeSOCKS5Proxy(t, providerAddress, socksNoAcceptableMethods, socksSucceeded).endpoint()
			},
			want: Result{Verdict: VerdictProxyNeedsPassword, Protocol: ProtocolSOCKS5},
		},
		{
			name:   "SOCKS5 proxy that can't reach the provider",
			answer: answerExitIP,
			startEndpoint: func(t *testing.T, providerAddress string) netip.AddrPort {
				return startFakeSOCKS5Proxy(t, providerAddress, socksNoAuthentication, socksGeneralFailure).endpoint()
			},
			want: Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolSOCKS5},
		},
		{
			name:   "SOCKS5 proxy to a provider that answers without an IP",
			answer: answerWithoutIP,
			startEndpoint: func(t *testing.T, providerAddress string) netip.AddrPort {
				return startFakeSOCKS5Proxy(t, providerAddress, socksNoAuthentication, socksSucceeded).endpoint()
			},
			want: Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolSOCKS5},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := startFakeProvider(t, "https", test.answer)
			endpoint := test.startEndpoint(t, provider.address())
			prober := newTestProber(t, provider)

			result, err := prober.Probe(context.Background(), endpoint)
			if err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if result != test.want {
				t.Errorf("Probe = %+v, want %+v", result, test.want)
			}
		})
	}
}

func TestProbeDoesNotRuleOutAProxyThatRunsOutOfTime(t *testing.T) {
	tests := []struct {
		name          string
		startEndpoint func(t *testing.T) netip.AddrPort
		want          Result
	}{
		{
			name: "before answering CONNECT",
			startEndpoint: func(t *testing.T) netip.AddrPort {
				return netip.MustParseAddrPort(listenWithoutAccepting(t).Addr().String())
			},
			want: Result{Verdict: VerdictNotVerified},
		},
		{
			name:          "after accepting the tunnel",
			startEndpoint: startStalledTunnelProxy,
			want:          Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prober := newTestProber(t, startFakeProvider(t, "https", answerExitIP))
			prober.attemptTimeout = 300 * time.Millisecond

			result, err := prober.Probe(context.Background(), test.startEndpoint(t))
			if err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if result != test.want {
				t.Errorf("Probe = %+v, want %+v", result, test.want)
			}
		})
	}
}

func TestProbeDoesNotFollowRedirects(t *testing.T) {
	elsewhere := startFakeProvider(t, "https", answerExitIP)
	provider := startFakeProvider(t, "https", func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, elsewhere.server.URL, http.StatusFound)
	})
	proxy := startFakeHTTPProxy(t, provider.address(), 0)
	prober := newTestProber(t, provider)

	result, err := prober.Probe(context.Background(), proxy.endpoint())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if want := (Result{Verdict: VerdictProxyCheckFailed, Protocol: ProtocolHTTP}); result != want {
		t.Errorf("Probe = %+v, want %+v", result, want)
	}
	if proxyRequests := proxy.recordedRequests(); len(proxyRequests) != 1 {
		t.Errorf("proxy received %d requests, want only the one to the provider: %+v", len(proxyRequests), proxyRequests)
	}
	if elsewhereHeaders := elsewhere.recordedHeaders(); len(elsewhereHeaders) != 0 {
		t.Errorf("redirect target received %d requests, want none", len(elsewhereHeaders))
	}
}

func TestProbeIgnoresProxyEnvironment(t *testing.T) {
	environmentProxy := listenWithoutAccepting(t)
	environmentProxyURL := "http://" + environmentProxy.Addr().String()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, environmentProxyURL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	provider := startFakeProvider(t, "https", answerExitIP)
	proxy := startFakeHTTPProxy(t, provider.address(), 0)
	prober := newTestProber(t, provider)

	result, err := prober.Probe(context.Background(), proxy.endpoint())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if result.Verdict != VerdictProxy {
		t.Errorf("Verdict = %v, want VerdictProxy", result.Verdict)
	}
	if hasPendingConnection(t, environmentProxy) {
		t.Error("the probe connected to the proxy in Wayout's own environment")
	}
}

func TestProbeOffSwitchMakesNoConnection(t *testing.T) {
	provider := startFakeProvider(t, "https", answerExitIP)
	endpoint := listenWithoutAccepting(t)
	prober, err := NewProber(config.Config{ProxyProbe: false, IPProvidersTunnel: []*url.URL{provider.url()}})
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}

	result, err := prober.Probe(context.Background(), netip.MustParseAddrPort(endpoint.Addr().String()))
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if want := (Result{Verdict: VerdictNotVerified}); result != want {
		t.Errorf("Probe = %+v, want %+v", result, want)
	}
	if hasPendingConnection(t, endpoint) {
		t.Error("the probe connected to the endpoint with probing off")
	}
	if providerHeaders := provider.recordedHeaders(); len(providerHeaders) != 0 {
		t.Errorf("provider received %d requests with probing off, want none", len(providerHeaders))
	}
}

func TestProbeCachesResult(t *testing.T) {
	provider := startFakeProvider(t, "https", answerExitIP)
	proxy := startFakeHTTPProxy(t, provider.address(), 0)
	prober := newTestProber(t, provider)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	prober.now = func() time.Time { return now }

	probeAt := func(probeTime time.Time) {
		t.Helper()
		now = probeTime
		result, err := prober.Probe(context.Background(), proxy.endpoint())
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if result.Verdict != VerdictProxy {
			t.Fatalf("Verdict = %v, want VerdictProxy", result.Verdict)
		}
	}

	start := now
	probeAt(start)
	probeAt(start.Add(cacheDuration - time.Second))
	if requestCount := len(proxy.recordedRequests()); requestCount != 1 {
		t.Errorf("proxy received %d requests within the cache duration, want 1", requestCount)
	}

	probeAt(start.Add(cacheDuration))
	if requestCount := len(proxy.recordedRequests()); requestCount != 2 {
		t.Errorf("proxy received %d requests after the cache expired, want 2", requestCount)
	}
}

func TestProbeRetriesSoonerWhenNothingAnswered(t *testing.T) {
	provider := startFakeProvider(t, "https", answerExitIP)
	prober := newTestProber(t, provider)
	prober.attemptTimeout = 100 * time.Millisecond
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	prober.now = func() time.Time { return now }
	endpoint := netip.MustParseAddrPort(listenWithoutAccepting(t).Addr().String())

	if _, err := prober.Probe(context.Background(), endpoint); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if expiresAt := prober.cachedResults[endpoint].expiresAt; !expiresAt.Equal(now.Add(notVerifiedCacheDuration)) {
		t.Errorf("the result expires at %v, want %v", expiresAt, now.Add(notVerifiedCacheDuration))
	}
}

func TestNewProberNeedsProvidersWhenOn(t *testing.T) {
	if _, err := NewProber(config.Config{ProxyProbe: true}); err == nil {
		t.Error("NewProber with probing on and no providers succeeded, want an error")
	}
}

func newTestProber(t *testing.T, provider *fakeProvider) *Prober {
	t.Helper()
	prober, err := NewProber(config.Config{ProxyProbe: true, IPProvidersTunnel: []*url.URL{provider.url()}})
	if err != nil {
		t.Fatalf("NewProber: %v", err)
	}
	if provider.server.TLS != nil {
		prober.rootCAs = x509.NewCertPool()
		prober.rootCAs.AddCert(provider.server.Certificate())
	}
	return prober
}

func answerExitIP(writer http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(writer, exitIP.String()+"\n")
}

type fakeProvider struct {
	server  *httptest.Server
	mutex   sync.Mutex
	headers []http.Header
}

func startFakeProvider(t *testing.T, scheme string, answer http.HandlerFunc) *fakeProvider {
	t.Helper()
	provider := &fakeProvider{}
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		provider.mutex.Lock()
		provider.headers = append(provider.headers, request.Header.Clone())
		provider.mutex.Unlock()
		answer(writer, request)
	})
	if scheme == "https" {
		provider.server = httptest.NewTLSServer(handler)
	} else {
		provider.server = httptest.NewServer(handler)
	}
	t.Cleanup(provider.server.Close)
	return provider
}

func (provider *fakeProvider) address() string {
	return provider.server.Listener.Addr().String()
}

// httptest's certificate is valid for example.com. The fake proxies ignore
// the name they are asked for and connect to the provider's listener.
func (provider *fakeProvider) hostAndPort() string {
	_, port, _ := net.SplitHostPort(provider.address())
	return net.JoinHostPort("example.com", port)
}

func (provider *fakeProvider) url() *url.URL {
	scheme := "http"
	if provider.server.TLS != nil {
		scheme = "https"
	}
	return &url.URL{Scheme: scheme, Host: provider.hostAndPort(), Path: "/"}
}

func (provider *fakeProvider) recordedHeaders() []http.Header {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return provider.headers
}

type recordedRequest struct {
	method string
	target string
	header http.Header
}

type fakeHTTPProxy struct {
	server   *httptest.Server
	mutex    sync.Mutex
	requests []recordedRequest
}

func startFakeHTTPProxy(t *testing.T, providerAddress string, refusalStatus int) *fakeHTTPProxy {
	t.Helper()
	proxy := &fakeHTTPProxy{}
	upstreamClient := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", providerAddress)
		},
	}}
	proxy.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		target := request.URL.String()
		if request.Method == http.MethodConnect {
			target = request.Host
		}
		proxy.mutex.Lock()
		proxy.requests = append(proxy.requests, recordedRequest{method: request.Method, target: target, header: request.Header.Clone()})
		proxy.mutex.Unlock()

		if refusalStatus != 0 {
			writer.WriteHeader(refusalStatus)
			return
		}
		if request.Method == http.MethodConnect {
			tunnel(writer, providerAddress)
			return
		}
		upstreamRequest, err := http.NewRequestWithContext(request.Context(), request.Method, request.URL.String(), nil)
		if err != nil {
			http.Error(writer, err.Error(), http.StatusBadGateway)
			return
		}
		upstreamRequest.Header = request.Header.Clone()
		upstreamResponse, err := upstreamClient.Do(upstreamRequest)
		if err != nil {
			http.Error(writer, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = upstreamResponse.Body.Close() }()
		writer.WriteHeader(upstreamResponse.StatusCode)
		_, _ = io.Copy(writer, upstreamResponse.Body)
	}))
	t.Cleanup(proxy.server.Close)
	return proxy
}

func (proxy *fakeHTTPProxy) endpoint() netip.AddrPort {
	return netip.MustParseAddrPort(proxy.server.Listener.Addr().String())
}

func (proxy *fakeHTTPProxy) recordedRequests() []recordedRequest {
	proxy.mutex.Lock()
	defer proxy.mutex.Unlock()
	return proxy.requests
}

func startStalledTunnelProxy(t *testing.T) netip.AddrPort {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		clientConnection, _, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = clientConnection.Close() }()
		_, _ = io.WriteString(clientConnection, "HTTP/1.1 200 Connection established\r\n\r\n")
		_, _ = io.Copy(io.Discard, clientConnection)
	}))
	t.Cleanup(proxy.Close)
	return netip.MustParseAddrPort(proxy.Listener.Addr().String())
}

func tunnel(writer http.ResponseWriter, providerAddress string) {
	upstream, err := net.Dial("tcp", providerAddress)
	if err != nil {
		http.Error(writer, err.Error(), http.StatusBadGateway)
		return
	}
	clientConnection, _, err := http.NewResponseController(writer).Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if _, err := io.WriteString(clientConnection, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		_ = upstream.Close()
		_ = clientConnection.Close()
		return
	}
	pipe(clientConnection, upstream)
}

const (
	socksNoAuthentication    byte = 0x00
	socksNoAcceptableMethods byte = 0xFF
	socksSucceeded           byte = 0x00
	socksGeneralFailure      byte = 0x01
)

type fakeSOCKS5Proxy struct {
	listener            net.Listener
	authenticationReply byte
	connectReply        byte
	mutex               sync.Mutex
	targets             []string
}

func startFakeSOCKS5Proxy(t *testing.T, providerAddress string, authenticationReply, connectReply byte) *fakeSOCKS5Proxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	proxy := &fakeSOCKS5Proxy{listener: listener, authenticationReply: authenticationReply, connectReply: connectReply}
	go func() {
		for {
			clientConnection, err := listener.Accept()
			if err != nil {
				return
			}
			go proxy.serve(clientConnection, providerAddress)
		}
	}()
	return proxy
}

func (proxy *fakeSOCKS5Proxy) endpoint() netip.AddrPort {
	return netip.MustParseAddrPort(proxy.listener.Addr().String())
}

func (proxy *fakeSOCKS5Proxy) recordedTargets() []string {
	proxy.mutex.Lock()
	defer proxy.mutex.Unlock()
	return proxy.targets
}

func (proxy *fakeSOCKS5Proxy) serve(clientConnection net.Conn, providerAddress string) {
	greeting := make([]byte, 2)
	if _, err := io.ReadFull(clientConnection, greeting); err != nil || greeting[0] != 5 {
		_ = clientConnection.Close()
		return
	}
	if _, err := io.ReadFull(clientConnection, make([]byte, greeting[1])); err != nil {
		_ = clientConnection.Close()
		return
	}
	if _, err := clientConnection.Write([]byte{5, proxy.authenticationReply}); err != nil || proxy.authenticationReply != socksNoAuthentication {
		_ = clientConnection.Close()
		return
	}

	requestHeader := make([]byte, 5)
	if _, err := io.ReadFull(clientConnection, requestHeader); err != nil || requestHeader[1] != 1 || requestHeader[3] != 3 {
		_ = clientConnection.Close()
		return
	}
	hostAndPort := make([]byte, int(requestHeader[4])+2)
	if _, err := io.ReadFull(clientConnection, hostAndPort); err != nil {
		_ = clientConnection.Close()
		return
	}
	host := string(hostAndPort[:requestHeader[4]])
	port := int(hostAndPort[len(hostAndPort)-2])<<8 | int(hostAndPort[len(hostAndPort)-1])
	proxy.mutex.Lock()
	proxy.targets = append(proxy.targets, net.JoinHostPort(host, strconv.Itoa(port)))
	proxy.mutex.Unlock()

	if proxy.connectReply != socksSucceeded {
		_, _ = clientConnection.Write([]byte{5, proxy.connectReply, 0, 1, 0, 0, 0, 0, 0, 0})
		_ = clientConnection.Close()
		return
	}
	upstream, err := net.Dial("tcp", providerAddress)
	if err != nil {
		_ = clientConnection.Close()
		return
	}
	if _, err := clientConnection.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		_ = upstream.Close()
		_ = clientConnection.Close()
		return
	}
	pipe(clientConnection, upstream)
}

func pipe(first, second net.Conn) {
	copied := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(first, second); copied <- struct{}{} }()
	go func() { _, _ = io.Copy(second, first); copied <- struct{}{} }()
	<-copied
	_ = first.Close()
	_ = second.Close()
	<-copied
}

func listenWithoutAccepting(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func hasPendingConnection(t *testing.T, listener *net.TCPListener) bool {
	t.Helper()
	if err := listener.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	connection, err := listener.Accept()
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}
