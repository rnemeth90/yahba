package api

import (
	"fmt"
	"net/url"
	"path"
	"strings"
)

func CoordinatorEndpoint(address, endpoint string) (string, error) {
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}

	u, err := url.Parse(address)
	if err != nil {
		return "", fmt.Errorf("invalid coordinator address: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("invalid coordinator address %q", address)
	}

	endpointURL, err := url.Parse(endpoint)
	if err != nil || endpointURL.IsAbs() || endpointURL.Host != "" {
		return "", fmt.Errorf("invalid coordinator endpoint %q", endpoint)
	}
	u.Path = path.Join(u.Path, endpointURL.Path)
	u.RawPath = ""
	u.RawQuery = endpointURL.RawQuery
	return u.String(), nil
}
