package main

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// validRelayURL: https/wss anywhere, http/ws only for true loopback
// hosts. Prefix checks are not enough (127.0.0.1.evil.example must
// fail), and neither are bare parses: userinfo (embedded
// credentials), query/fragment, whitespace/control characters and
// out-of-range ports are all rejected, since the relay URL is
// joined with paths and handed to other components.
func validRelayURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" || strings.ContainsAny(u, " \t\r\n") {
		return false
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return false
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https", "wss":
		return parsed.Hostname() != ""
	case "http", "ws":
		host := parsed.Hostname()
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return false
}
