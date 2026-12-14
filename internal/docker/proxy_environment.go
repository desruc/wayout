package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

type ProxyEnvironment struct {
	HTTPProxy           string
	HTTPSProxy          string
	AllProxy            string
	HTTPProxyLowercase  string
	HTTPSProxyLowercase string
	AllProxyLowercase   string
}

func (environment *ProxyEnvironment) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	openingToken, err := decoder.Token()
	if err != nil {
		return err
	}
	if openingToken == nil {
		return nil
	}
	if openingToken != json.Delim('[') {
		return errNotEnvironmentArray
	}

	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		entry, isString := token.(string)
		if !isString {
			return errNotEnvironmentArray
		}

		name, value, _ := strings.Cut(entry, "=")
		switch name {
		case "HTTP_PROXY":
			environment.HTTPProxy = withoutCredentials(value)
		case "HTTPS_PROXY":
			environment.HTTPSProxy = withoutCredentials(value)
		case "ALL_PROXY":
			environment.AllProxy = withoutCredentials(value)
		case "http_proxy":
			environment.HTTPProxyLowercase = withoutCredentials(value)
		case "https_proxy":
			environment.HTTPSProxyLowercase = withoutCredentials(value)
		case "all_proxy":
			environment.AllProxyLowercase = withoutCredentials(value)
		}
	}
	return nil
}

var errNotEnvironmentArray = errors.New("want the environment as an array of NAME=value strings")

func withoutCredentials(proxyURL string) string {
	schemePrefix := ""
	if scheme, afterScheme, hasScheme := strings.Cut(proxyURL, "://"); hasScheme && !strings.ContainsAny(scheme, ":@") {
		schemePrefix, proxyURL = scheme+"://", afterScheme
	}
	return schemePrefix + proxyURL[strings.LastIndex(proxyURL, "@")+1:]
}
