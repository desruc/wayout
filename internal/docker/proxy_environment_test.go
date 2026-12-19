package docker

import (
	"slices"
	"testing"
)

func TestProxyEnvironmentKeepsOnlyProxyVariablesWithoutCredentials(t *testing.T) {
	var environment ProxyEnvironment
	environmentJSON := `[
		"HTTP_PROXY=http://user:secret@proxy-1:3128",
		"HTTPS_PROXY=user:secret@proxy-1:3128",
		"ALL_PROXY=socks5h://user:p@ss@proxy-1:1080",
		"http_proxy=http://proxy-1:3128",
		"https_proxy=user:p://ss@proxy-1:3128",
		"all_proxy=socks5://proxy-1:1080",
		"NO_PROXY=localhost",
		"HTTP_PROXY_PASSWORD=secret",
		"API_KEY=fake-secret"
	]`
	if err := environment.UnmarshalJSON([]byte(environmentJSON)); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}

	want := ProxyEnvironment{
		HTTPProxy:           "http://proxy-1:3128",
		HTTPSProxy:          "proxy-1:3128",
		AllProxy:            "socks5h://proxy-1:1080",
		HTTPProxyLowercase:  "http://proxy-1:3128",
		HTTPSProxyLowercase: "proxy-1:3128",
		AllProxyLowercase:   "socks5://proxy-1:1080",
	}
	if environment != want {
		t.Errorf("UnmarshalJSON =\n%+v\nwant\n%+v", environment, want)
	}
}

func TestProxyEnvironmentListsEachProxyURLOnce(t *testing.T) {
	environment := ProxyEnvironment{
		HTTPProxy:          "http://proxy-1:3128",
		HTTPSProxy:         "http://proxy-1:3128",
		HTTPProxyLowercase: "http://proxy-1:3128",
		AllProxyLowercase:  "socks5://proxy-1:1080",
	}

	want := []string{"http://proxy-1:3128", "socks5://proxy-1:1080"}
	if got := environment.ProxyURLs(); !slices.Equal(got, want) {
		t.Errorf("ProxyURLs() = %v, want %v", got, want)
	}
}
