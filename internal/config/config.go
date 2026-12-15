package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Listen            string
	DataDir           string
	ProcRoot          string
	Docker            DockerEndpoint
	Retention         time.Duration
	ProxyProbe        bool
	ExitIPCheck       bool
	IPProvidersDirect []*url.URL
	IPProvidersTunnel []*url.URL
	LogLevel          slog.Level
}

type DockerEndpoint struct {
	Network string
	Address string
}

func Load(environ []string) (Config, error) {
	reader := newEnvironmentReader(environ)

	config := Config{
		Listen:            readValue(reader, "WAYOUT_LISTEN", ":3020", parseListen),
		DataDir:           readValue(reader, "WAYOUT_DATA_DIR", "/data", parsePath),
		ProcRoot:          readValue(reader, "WAYOUT_PROC_ROOT", "/proc", parsePath),
		Docker:            readValue(reader, "DOCKER_HOST", "unix:///var/run/docker.sock", parseDockerHost),
		Retention:         readValue(reader, "WAYOUT_RETENTION", "30d", parseRetention),
		ProxyProbe:        readValue(reader, "WAYOUT_PROXY_PROBE", "true", parseBool),
		ExitIPCheck:       readValue(reader, "WAYOUT_EXIT_IP_CHECK", "true", parseBool),
		IPProvidersDirect: readValue(reader, "WAYOUT_IP_PROVIDERS_DIRECT", "https://am.i.mullvad.net/ip,https://v4.ident.me/,https://ipv4.seeip.org/", parseProviders),
		IPProvidersTunnel: readValue(reader, "WAYOUT_IP_PROVIDERS_TUNNEL", "https://ipv4.icanhazip.com/,https://checkip.amazonaws.com/,https://ipinfo.io/ip", parseProviders),
		LogLevel:          readValue(reader, "WAYOUT_LOG_LEVEL", "info", parseLogLevel),
	}

	if config.ExitIPCheck {
		for _, directURL := range config.IPProvidersDirect {
			for _, tunnelURL := range config.IPProvidersTunnel {
				directHost := "." + strings.ToLower(directURL.Hostname())
				tunnelHost := "." + strings.ToLower(tunnelURL.Hostname())
				if strings.HasSuffix(directHost, tunnelHost) || strings.HasSuffix(tunnelHost, directHost) {
					reader.errs = append(reader.errs, fmt.Errorf("WAYOUT_IP_PROVIDERS_DIRECT lists %s and WAYOUT_IP_PROVIDERS_TUNNEL lists %s, which is the same host or a subdomain of it, so one provider could link this server's own IP to the VPN's; list different providers in each", directURL.Hostname(), tunnelURL.Hostname()))
				}
			}
		}
	}

	for _, unknownName := range reader.unreadWayoutNames() {
		reader.errs = append(reader.errs, fmt.Errorf("unknown variable %s", unknownName))
	}

	if len(reader.errs) > 0 {
		return Config{}, errors.Join(reader.errs...)
	}
	return config, nil
}

type environmentReader struct {
	values    map[string]string
	readNames map[string]bool
	errs      []error
}

func newEnvironmentReader(environ []string) *environmentReader {
	values := make(map[string]string, len(environ))
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}
	return &environmentReader{values: values, readNames: map[string]bool{}}
}

func readValue[T any](reader *environmentReader, name, defaultValue string, parse func(string) (T, error)) T {
	reader.readNames[name] = true

	rawValue := reader.values[name]
	if rawValue == "" {
		rawValue = defaultValue
	}

	value, err := parse(rawValue)
	if err != nil {
		reader.errs = append(reader.errs, fmt.Errorf("%s=%q: %w", name, rawValue, err))
	}
	return value
}

func (reader *environmentReader) unreadWayoutNames() []string {
	var unreadNames []string
	for name := range reader.values {
		if strings.HasPrefix(name, "WAYOUT_") && !reader.readNames[name] {
			unreadNames = append(unreadNames, name)
		}
	}
	slices.Sort(unreadNames)
	return unreadNames
}

func parsePath(value string) (string, error) {
	return value, nil
}

func parseListen(value string) (string, error) {
	_, port, err := net.SplitHostPort(value)
	if err != nil {
		return "", errors.New("want host:port or :port, such as :3020")
	}
	if portNumber, err := strconv.ParseUint(port, 10, 16); err != nil || portNumber == 0 {
		return "", errors.New("want a port from 1 to 65535")
	}
	return value, nil
}

func parseDockerHost(value string) (DockerEndpoint, error) {
	dockerHostURL, err := url.Parse(value)
	if err != nil {
		return DockerEndpoint{}, errors.New("want unix:///path/to/docker.sock or tcp://host:port")
	}

	switch dockerHostURL.Scheme {
	case "unix":
		if dockerHostURL.Host != "" || dockerHostURL.Path == "" {
			return DockerEndpoint{}, errors.New("want an absolute socket path, such as unix:///var/run/docker.sock")
		}
		return DockerEndpoint{Network: "unix", Address: dockerHostURL.Path}, nil
	case "tcp":
		_, port, err := net.SplitHostPort(dockerHostURL.Host)
		if err != nil || dockerHostURL.Path != "" {
			return DockerEndpoint{}, errors.New("want tcp://host:port, such as tcp://docker-proxy:2375")
		}
		if portNumber, err := strconv.ParseUint(port, 10, 16); err != nil || portNumber == 0 {
			return DockerEndpoint{}, errors.New("want a port from 1 to 65535")
		}
		return DockerEndpoint{Network: "tcp", Address: dockerHostURL.Host}, nil
	default:
		return DockerEndpoint{}, errors.New("want a unix:// or tcp:// address")
	}
}

func parseRetention(value string) (time.Duration, error) {
	daysText, hasDaySuffix := strings.CutSuffix(value, "d")
	days, err := strconv.ParseUint(daysText, 10, 16)
	if !hasDaySuffix || err != nil || days == 0 {
		return 0, errors.New("want whole days from 1d to 65535d, such as 30d")
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

func parseBool(value string) (bool, error) {
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, errors.New("want true or false")
	}
	return parsed, nil
}

func parseProviders(value string) ([]*url.URL, error) {
	if value == "" {
		return nil, nil
	}

	var providerURLs []*url.URL
	for entry := range strings.SplitSeq(value, ",") {
		trimmedEntry := strings.TrimSpace(entry)
		providerURL, err := url.Parse(trimmedEntry)
		if err != nil || strings.Contains(trimmedEntry, " ") || (providerURL.Scheme != "http" && providerURL.Scheme != "https") || providerURL.Host == "" {
			return nil, fmt.Errorf("want comma-separated http:// or https:// URLs, but %q is not one", trimmedEntry)
		}
		providerURLs = append(providerURLs, providerURL)
	}
	return providerURLs, nil
}

func parseLogLevel(value string) (slog.Level, error) {
	switch value {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, errors.New("want debug, info, warn or error")
	}
}
