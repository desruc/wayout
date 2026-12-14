package ipecho

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	userAgent           = "curl/8.7.1"
	dialTimeout         = 5 * time.Second
	longestAnswerLength = 64
)

type Answer struct {
	Status  int
	Address netip.Addr
}

func NewProxyTransport(proxyURL *url.URL, rootCAs *x509.CertPool) *http.Transport {
	return &http.Transport{
		Proxy:              http.ProxyURL(proxyURL),
		DialContext:        (&net.Dialer{Timeout: dialTimeout}).DialContext,
		ProxyConnectHeader: http.Header{"User-Agent": {userAgent}},
		TLSClientConfig:    &tls.Config{RootCAs: rootCAs},
		DisableCompression: true,
	}
}

func NewDirectTransport(rootCAs *x509.CertPool) *http.Transport {
	dialer := &net.Dialer{Timeout: dialTimeout}
	return &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", address)
		},
		TLSClientConfig:    &tls.Config{RootCAs: rootCAs},
		DisableCompression: true,
	}
}

func Fetch(ctx context.Context, transport *http.Transport, providerURL *url.URL) Answer {
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, providerURL.String(), nil)
	if err != nil {
		return Answer{}
	}
	request.Header = http.Header{"User-Agent": {userAgent}, "Accept": {"*/*"}}

	response, err := client.Do(request)
	if err != nil {
		return Answer{}
	}
	defer func() { _ = response.Body.Close() }()

	answer := Answer{Status: response.StatusCode}
	if response.StatusCode != http.StatusOK {
		return answer
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, longestAnswerLength))
	if err != nil {
		return answer
	}
	if address, err := netip.ParseAddr(strings.TrimSpace(string(body))); err == nil {
		answer.Address = address.Unmap()
	}
	return answer
}
