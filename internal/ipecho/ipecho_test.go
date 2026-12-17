package ipecho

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
	"sync"
	"testing"
)

var exitIP = netip.MustParseAddr("203.0.113.7")

func TestDirectFetchSendsOnlyGenericHeaders(t *testing.T) {
	provider := startFakeProvider(t, "tcp4")

	answer := Fetch(context.Background(), provider.directTransport(), provider.url())

	if want := (Answer{Status: http.StatusOK, Address: exitIP}); answer != want {
		t.Errorf("Fetch = %+v, want %+v", answer, want)
	}
	wantHeaders := []http.Header{{"User-Agent": {"curl/8.7.1"}, "Accept": {"*/*"}}}
	if headers := provider.recordedHeaders(); !reflect.DeepEqual(headers, wantHeaders) {
		t.Errorf("provider received headers %v, want %v", headers, wantHeaders)
	}
}

func TestDirectTransportHasNoProxy(t *testing.T) {
	if transport := NewDirectTransport(nil); transport.Proxy != nil {
		t.Error("the direct transport has a Proxy function, so it may use a proxy from Wayout's own environment")
	}
}

func TestDirectFetchUsesIPv4Only(t *testing.T) {
	provider := startFakeProvider(t, "tcp6")

	answer := Fetch(context.Background(), provider.directTransport(), provider.url())

	if answer != (Answer{}) {
		t.Errorf("Fetch from an IPv6-only provider = %+v, want no answer", answer)
	}
	if headers := provider.recordedHeaders(); len(headers) != 0 {
		t.Errorf("IPv6-only provider received %d requests, want none", len(headers))
	}
}

type fakeProvider struct {
	server  *httptest.Server
	mutex   sync.Mutex
	headers []http.Header
}

func startFakeProvider(t *testing.T, network string) *fakeProvider {
	t.Helper()
	loopbackAddress := map[string]string{"tcp4": "127.0.0.1:0", "tcp6": "[::1]:0"}[network]
	listener, err := net.Listen(network, loopbackAddress)
	if err != nil {
		t.Skipf("can't listen on %s: %v", loopbackAddress, err)
	}
	provider := &fakeProvider{}
	provider.server = httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		provider.mutex.Lock()
		provider.headers = append(provider.headers, request.Header.Clone())
		provider.mutex.Unlock()
		_, _ = io.WriteString(writer, exitIP.String()+"\n")
	}))
	_ = provider.server.Listener.Close()
	provider.server.Listener = listener
	provider.server.StartTLS()
	t.Cleanup(provider.server.Close)
	return provider
}

func (provider *fakeProvider) directTransport() *http.Transport {
	rootCAs := x509.NewCertPool()
	rootCAs.AddCert(provider.server.Certificate())
	return NewDirectTransport(rootCAs)
}

func (provider *fakeProvider) url() *url.URL {
	providerURL, _ := url.Parse(provider.server.URL)
	return providerURL
}

func (provider *fakeProvider) recordedHeaders() []http.Header {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return provider.headers
}
