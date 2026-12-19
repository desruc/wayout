package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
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
		for _, variable := range environment.variables() {
			if variable.name == name {
				*variable.value = withoutCredentials(value)
			}
		}
	}
	return nil
}

func (environment ProxyEnvironment) MarshalJSON() ([]byte, error) {
	entries := []string{}
	for _, variable := range environment.variables() {
		if *variable.value != "" {
			entries = append(entries, variable.name+"="+*variable.value)
		}
	}
	return json.Marshal(entries)
}

func (environment ProxyEnvironment) MapValues(mapValue func(string) (string, error)) (ProxyEnvironment, error) {
	for _, variable := range environment.variables() {
		mappedValue, err := mapValue(*variable.value)
		if err != nil {
			return ProxyEnvironment{}, err
		}
		*variable.value = mappedValue
	}
	return environment, nil
}

func (environment ProxyEnvironment) ProxyURLs() []string {
	var proxyURLs []string
	for _, variable := range environment.variables() {
		if *variable.value != "" && !slices.Contains(proxyURLs, *variable.value) {
			proxyURLs = append(proxyURLs, *variable.value)
		}
	}
	return proxyURLs
}

type proxyVariable struct {
	name  string
	value *string
}

func (environment *ProxyEnvironment) variables() []proxyVariable {
	return []proxyVariable{
		{"HTTP_PROXY", &environment.HTTPProxy},
		{"HTTPS_PROXY", &environment.HTTPSProxy},
		{"ALL_PROXY", &environment.AllProxy},
		{"http_proxy", &environment.HTTPProxyLowercase},
		{"https_proxy", &environment.HTTPSProxyLowercase},
		{"all_proxy", &environment.AllProxyLowercase},
	}
}

var errNotEnvironmentArray = errors.New("want the environment as an array of NAME=value strings")

func withoutCredentials(proxyURL string) string {
	schemePrefix := ""
	if scheme, afterScheme, hasScheme := strings.Cut(proxyURL, "://"); hasScheme && !strings.ContainsAny(scheme, ":@") {
		schemePrefix, proxyURL = scheme+"://", afterScheme
	}
	return schemePrefix + proxyURL[strings.LastIndex(proxyURL, "@")+1:]
}
