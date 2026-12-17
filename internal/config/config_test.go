package config

import (
	"log/slog"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	config, err := Load(nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{
		Listen:      ":3020",
		DataDir:     "/data",
		ProcRoot:    "/proc",
		Docker:      DockerEndpoint{Network: "unix", Address: "/var/run/docker.sock"},
		Retention:   30 * 24 * time.Hour,
		ProxyProbe:  true,
		ExitIPCheck: true,
		IPProvidersDirect: []*url.URL{
			mustParseURL(t, "https://am.i.mullvad.net/ip"),
			mustParseURL(t, "https://v4.ident.me/"),
			mustParseURL(t, "https://ipv4.seeip.org/"),
		},
		IPProvidersTunnel: []*url.URL{
			mustParseURL(t, "https://ipv4.icanhazip.com/"),
			mustParseURL(t, "https://checkip.amazonaws.com/"),
			mustParseURL(t, "https://ipinfo.io/ip"),
		},
		LogLevel: slog.LevelInfo,
	}
	if !reflect.DeepEqual(config, want) {
		t.Errorf("Load(nil) =\n%+v\nwant\n%+v", config, want)
	}
}

func TestLoadReadsEveryVariable(t *testing.T) {
	environ := []string{
		"WAYOUT_LISTEN=127.0.0.1:8080",
		"WAYOUT_DATA_DIR=/srv/wayout",
		"WAYOUT_PROC_ROOT=./testdata/proc",
		"DOCKER_HOST=tcp://docker-proxy:2375",
		"WAYOUT_RETENTION=7d",
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_EXIT_IP_CHECK=false",
		"WAYOUT_IP_PROVIDERS_DIRECT=https://direct-1.example/ip, https://direct-2.example/ip",
		"WAYOUT_IP_PROVIDERS_TUNNEL=http://tunnel-1.example/",
		"WAYOUT_LOG_LEVEL=debug",
		"PATH=/usr/bin",
	}

	config, err := Load(environ)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{
		Listen:      "127.0.0.1:8080",
		DataDir:     "/srv/wayout",
		ProcRoot:    "./testdata/proc",
		Docker:      DockerEndpoint{Network: "tcp", Address: "docker-proxy:2375"},
		Retention:   7 * 24 * time.Hour,
		ProxyProbe:  false,
		ExitIPCheck: false,
		IPProvidersDirect: []*url.URL{
			mustParseURL(t, "https://direct-1.example/ip"),
			mustParseURL(t, "https://direct-2.example/ip"),
		},
		IPProvidersTunnel: []*url.URL{mustParseURL(t, "http://tunnel-1.example/")},
		LogLevel:          slog.LevelDebug,
	}
	if !reflect.DeepEqual(config, want) {
		t.Errorf("Load =\n%+v\nwant\n%+v", config, want)
	}
}

func TestLoadTreatsEmptyValueAsUnset(t *testing.T) {
	config, err := Load([]string{"WAYOUT_RETENTION="})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := 30 * 24 * time.Hour; config.Retention != want {
		t.Errorf("Retention = %v, want %v", config.Retention, want)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		variable  string
		wantError string
	}{
		{"WAYOUT_LISTEN=3020", `WAYOUT_LISTEN="3020": want host:port or :port`},
		{"WAYOUT_LISTEN=:0", `WAYOUT_LISTEN=":0": want a port from 1 to 65535`},
		{"WAYOUT_LISTEN=:70000", `WAYOUT_LISTEN=":70000": want a port from 1 to 65535`},
		{"DOCKER_HOST=ssh://user@server", `DOCKER_HOST="ssh://user@server": want a unix:// or tcp:// address`},
		{"DOCKER_HOST=/var/run/docker.sock", `DOCKER_HOST="/var/run/docker.sock": want a unix:// or tcp:// address`},
		{"DOCKER_HOST=unix://docker.sock", `DOCKER_HOST="unix://docker.sock": want an absolute socket path`},
		{"DOCKER_HOST=tcp://docker-proxy", `DOCKER_HOST="tcp://docker-proxy": want tcp://host:port`},
		{"DOCKER_HOST=tcp://docker-proxy:", `DOCKER_HOST="tcp://docker-proxy:": want a port from 1 to 65535`},
		{"DOCKER_HOST=tcp://docker-proxy:0", `DOCKER_HOST="tcp://docker-proxy:0": want a port from 1 to 65535`},
		{"DOCKER_HOST=tcp://docker-proxy:70000", `DOCKER_HOST="tcp://docker-proxy:70000": want a port from 1 to 65535`},
		{"WAYOUT_RETENTION=30", `WAYOUT_RETENTION="30": want whole days`},
		{"WAYOUT_RETENTION=720h", `WAYOUT_RETENTION="720h": want whole days`},
		{"WAYOUT_RETENTION=1.5d", `WAYOUT_RETENTION="1.5d": want whole days`},
		{"WAYOUT_RETENTION=0d", `WAYOUT_RETENTION="0d": want whole days`},
		{"WAYOUT_RETENTION=-1d", `WAYOUT_RETENTION="-1d": want whole days`},
		{"WAYOUT_PROXY_PROBE=yes", `WAYOUT_PROXY_PROBE="yes": want true or false`},
		{"WAYOUT_EXIT_IP_CHECK=off", `WAYOUT_EXIT_IP_CHECK="off": want true or false`},
		{"WAYOUT_IP_PROVIDERS_DIRECT=https://a.example/,", `but "" is not one`},
		{"WAYOUT_IP_PROVIDERS_TUNNEL=ftp://a.example/", `but "ftp://a.example/" is not one`},
		{"WAYOUT_IP_PROVIDERS_TUNNEL=https://a.example/ip https://b.example/ip", `but "https://a.example/ip https://b.example/ip" is not one`},
		{"WAYOUT_IP_PROVIDERS_DIRECT=http://IPV4.ICANHAZIP.com:80/other", "WAYOUT_IP_PROVIDERS_DIRECT lists IPV4.ICANHAZIP.com and WAYOUT_IP_PROVIDERS_TUNNEL lists ipv4.icanhazip.com"},
		{"WAYOUT_IP_PROVIDERS_DIRECT=https://icanhazip.com/", "WAYOUT_IP_PROVIDERS_DIRECT lists icanhazip.com and WAYOUT_IP_PROVIDERS_TUNNEL lists ipv4.icanhazip.com"},
		{"WAYOUT_IP_PROVIDERS_TUNNEL=https://seeip.org/", "WAYOUT_IP_PROVIDERS_DIRECT lists ipv4.seeip.org and WAYOUT_IP_PROVIDERS_TUNNEL lists seeip.org"},
		{"WAYOUT_LOG_LEVEL=verbose", `WAYOUT_LOG_LEVEL="verbose": want debug, info, warn or error`},
	}

	for _, test := range tests {
		t.Run(test.variable, func(t *testing.T) {
			_, err := Load([]string{test.variable})
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("Load error = %v, want it to contain %q", err, test.wantError)
			}
		})
	}
}

func TestLoadAllowsAHostInBothProviderListsWhenExitIPChecksAreOff(t *testing.T) {
	_, err := Load([]string{"WAYOUT_EXIT_IP_CHECK=false", "WAYOUT_IP_PROVIDERS_TUNNEL=https://am.i.mullvad.net/ip"})
	if err != nil {
		t.Errorf("Load: %v", err)
	}
}

func TestLoadAllowsProviderHostsThatOnlyEndInTheSameLetters(t *testing.T) {
	_, err := Load([]string{"WAYOUT_IP_PROVIDERS_DIRECT=https://myipinfo.io/"})
	if err != nil {
		t.Errorf("Load: %v", err)
	}
}

func TestLoadRejectsUnknownWayoutVariables(t *testing.T) {
	_, err := Load([]string{"WAYOUT_RETENTON=7d", "DOCKER_CONFIG=/root/.docker"})

	if err == nil || err.Error() != "unknown variable WAYOUT_RETENTON" {
		t.Errorf("Load error = %v, want only the unknown WAYOUT_RETENTON", err)
	}
}

func TestLoadReportsEveryError(t *testing.T) {
	_, err := Load([]string{"WAYOUT_LOG_LEVEL=loud", "WAYOUT_RETENTION=forever", "WAYOUT_TYPO=1"})
	if err == nil {
		t.Fatal("Load succeeded, want errors")
	}

	want := strings.Join([]string{
		`WAYOUT_RETENTION="forever": want whole days from 1d to 65535d, such as 30d`,
		`WAYOUT_LOG_LEVEL="loud": want debug, info, warn or error`,
		`unknown variable WAYOUT_TYPO`,
	}, "\n")
	if err.Error() != want {
		t.Errorf("Load error =\n%v\nwant\n%v", err, want)
	}
}

func mustParseURL(t *testing.T, rawURL string) *url.URL {
	t.Helper()
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	return parsedURL
}
