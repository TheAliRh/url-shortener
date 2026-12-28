package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

var (
	baseURL  string
	baseHost string // normalized "host:port" of BaseURL, used to block self-referencing links
)

// initBaseURL validates the public base URL once at startup.
func initBaseURL() error {
	raw := os.Getenv("BaseURL")
	if raw == "" {
		return fmt.Errorf("missing required environment variable BaseURL")
	}

	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid BaseURL %q: must look like http://host:port or https://domain", raw)
	}

	baseURL = raw
	baseHost = normalizeHost(u)
	return nil
}

// serverAddressFromEnv builds the listen address from HOST and PORT.
func serverAddressFromEnv() (string, error) {
	return serverAddress(os.Getenv("HOST"), os.Getenv("PORT"))
}

// serverAddress validates port and builds the address the server listens on.
// An empty host means all interfaces. IPv6 hosts are given without brackets.
func serverAddress(host, port string) (string, error) {
	if port == "" {
		return "", fmt.Errorf("missing required environment variable PORT")
	}

	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", fmt.Errorf("invalid PORT %q: must be an integer from 1 to 65535", port)
	}

	return net.JoinHostPort(host, port), nil
}

// normalizeHost lowercases the host, strips a trailing dot and makes the port
// explicit (80/443 defaults), so "Example.com", "example.com." and
// "example.com:443" all compare equal.
func normalizeHost(u *url.URL) string {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")

	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

// shortLink builds the full, clickable link for a short code: <BaseURL>/<code>.
func shortLink(code string) (string, error) {
	return url.JoinPath(baseURL, code)
}
