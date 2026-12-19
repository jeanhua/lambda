package platform

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
)

// HTTPProxyFunc returns the proxy selector used by Lambda's HTTP clients.
//
// Resolution order:
//  1. Proxy environment variables (HTTP_PROXY, HTTPS_PROXY, ALL_PROXY and
//     NO_PROXY, upper or lower case) when any proxy variable is set.
//  2. The current user's operating system proxy settings when no proxy
//     environment variable is set (Windows WinINET Internet Settings and
//     macOS System Configuration). Browsers such as Chrome and Edge use the
//     same settings, while Go's net/http.ProxyFromEnvironment only reads
//     environment variables.
//  3. A direct connection.
//
// Localhost and loopback destinations are always reached directly, matching
// browser behavior and net/http.ProxyFromEnvironment.
func HTTPProxyFunc() func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		return proxyForURL(req.URL)
	}
}

type envProxyConfig struct {
	httpProxy  string
	httpsProxy string
	allProxy   string
	noProxy    string
	cgi        bool
}

type systemProxyConfig struct {
	httpProxy  string
	httpsProxy string
	bypass     []string
}

func readEnvProxyConfig() envProxyConfig {
	return envProxyConfig{
		httpProxy:  firstNonEmptyEnv("HTTP_PROXY", "http_proxy"),
		httpsProxy: firstNonEmptyEnv("HTTPS_PROXY", "https_proxy"),
		allProxy:   firstNonEmptyEnv("ALL_PROXY", "all_proxy"),
		noProxy:    firstNonEmptyEnv("NO_PROXY", "no_proxy"),
		cgi:        os.Getenv("REQUEST_METHOD") != "",
	}
}

func firstNonEmptyEnv(names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

func proxyForURL(u *url.URL) (*url.URL, error) {
	if u == nil {
		return nil, nil
	}
	env := readEnvProxyConfig()
	if env.hasProxy() {
		return resolveProxy(u, env, systemProxyConfig{})
	}
	return resolveProxy(u, env, readSystemProxyConfig())
}

func (c envProxyConfig) hasProxy() bool {
	return c.httpProxy != "" || c.httpsProxy != "" || c.allProxy != ""
}

func resolveProxy(u *url.URL, env envProxyConfig, sys systemProxyConfig) (*url.URL, error) {
	if u == nil {
		return nil, nil
	}
	if env.hasProxy() {
		return proxyFromEnvironment(u, env)
	}
	return proxyFromSystem(u, sys, env.noProxy)
}

func proxyFromEnvironment(u *url.URL, env envProxyConfig) (*url.URL, error) {
	var raw string
	switch strings.ToLower(u.Scheme) {
	case "https":
		raw = env.httpsProxy
	case "http":
		if env.cgi && env.httpProxy != "" {
			return nil, errors.New("refusing to use HTTP_PROXY value in CGI environment; see golang.org/s/cgihttpproxy")
		}
		raw = env.httpProxy
	default:
		return nil, nil
	}
	if raw == "" {
		raw = env.allProxy
	}
	if raw == "" {
		return nil, nil
	}
	if isLocalhostHost(u.Hostname()) || matchesNoProxy(u, env.noProxy) {
		return nil, nil
	}
	proxy, err := parseProxyURL(raw, "http")
	if err != nil {
		// Match net/http.ProxyFromEnvironment: malformed values are ignored.
		return nil, nil
	}
	return proxy, nil
}

func proxyFromSystem(u *url.URL, cfg systemProxyConfig, noProxyEnv string) (*url.URL, error) {
	var raw string
	switch strings.ToLower(u.Scheme) {
	case "https":
		raw = cfg.httpsProxy
	case "http":
		raw = cfg.httpProxy
	default:
		return nil, nil
	}
	if raw == "" {
		return nil, nil
	}
	if isLocalhostHost(u.Hostname()) || matchesNoProxy(u, noProxyEnv) || matchesSystemBypass(u, cfg.bypass) {
		return nil, nil
	}
	proxy, err := parseProxyURL(raw, "http")
	if err != nil {
		return nil, nil
	}
	return proxy, nil
}

func parseProxyURL(raw, defaultScheme string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("代理地址为空")
	}
	if defaultScheme == "" {
		defaultScheme = "http"
	}
	if !strings.Contains(raw, "://") {
		raw = defaultScheme + "://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("无效的代理地址 %q", raw)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	case "socks", "socks4", "socks4a":
		scheme = "socks5"
	default:
		return nil, fmt.Errorf("不支持的代理协议 %q", parsed.Scheme)
	}
	parsed.Scheme = scheme
	return parsed, nil
}

func withDefaultProxyScheme(addr, scheme string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" || strings.Contains(addr, "://") {
		return addr
	}
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + addr
}

// parseWindowsProxyConfig parses the WinINET ProxyServer and ProxyOverride
// registry values. ProxyServer is either "host:port" (used for every
// protocol) or a semicolon-separated "scheme=host:port" list.
func parseWindowsProxyConfig(server, override string) systemProxyConfig {
	cfg := systemProxyConfig{}
	for _, entry := range strings.Split(override, ";") {
		if entry = strings.TrimSpace(entry); entry != "" {
			cfg.bypass = append(cfg.bypass, entry)
		}
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return cfg
	}
	if !strings.Contains(server, "=") {
		cfg.httpProxy = withDefaultProxyScheme(server, "http")
		cfg.httpsProxy = cfg.httpProxy
		return cfg
	}
	entries := map[string]string{}
	for _, part := range strings.Split(server, ";") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if key == "" || value == "" {
			continue
		}
		entries[key] = value
	}
	pick := func(keys ...string) (value, scheme string) {
		for _, key := range keys {
			v := entries[key]
			if v == "" {
				continue
			}
			switch key {
			case "socks", "socks4", "socks4a", "socks5":
				return v, "socks5"
			default:
				return v, "http"
			}
		}
		return "", ""
	}
	if addr, scheme := pick("http", "socks5", "socks4a", "socks4", "socks"); addr != "" {
		cfg.httpProxy = withDefaultProxyScheme(addr, scheme)
	}
	// An HTTP proxy serves HTTPS targets via CONNECT, so fall back to it when
	// no dedicated HTTPS entry is configured.
	if addr, scheme := pick("https", "http", "socks5", "socks4a", "socks4", "socks"); addr != "" {
		cfg.httpsProxy = withDefaultProxyScheme(addr, scheme)
	}
	return cfg
}

// parseDarwinProxyOutput parses the output of `scutil --proxy`.
func parseDarwinProxyOutput(output string) systemProxyConfig {
	values := map[string]string{}
	var exceptions []string
	inExceptions := false
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if inExceptions {
			if strings.HasPrefix(line, "}") {
				inExceptions = false
				continue
			}
			if _, value, ok := strings.Cut(line, ":"); ok {
				if value = strings.TrimSpace(value); value != "" {
					exceptions = append(exceptions, value)
				}
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "ExceptionsList" {
			inExceptions = true
			continue
		}
		if key != "" {
			values[key] = value
		}
	}
	cfg := systemProxyConfig{bypass: exceptions}
	var httpURL, httpsURL, socksURL string
	if values["HTTPEnable"] == "1" {
		httpURL = darwinProxyAddress(values["HTTPProxy"], values["HTTPPort"], "http")
	}
	if values["HTTPSEnable"] == "1" {
		// The macOS HTTPS proxy is itself an HTTP proxy (CONNECT) in practice.
		httpsURL = darwinProxyAddress(values["HTTPSProxy"], values["HTTPSPort"], "http")
	}
	if values["SOCKSEnable"] == "1" {
		socksURL = darwinProxyAddress(values["SOCKSProxy"], values["SOCKSPort"], "socks5")
	}
	if httpURL == "" {
		httpURL = socksURL
	}
	if httpsURL == "" {
		httpsURL = socksURL
	}
	cfg.httpProxy = httpURL
	cfg.httpsProxy = httpsURL
	return cfg
}

func darwinProxyAddress(host, port, scheme string) string {
	host = strings.TrimSpace(host)
	port = strings.TrimSpace(port)
	if host == "" {
		return ""
	}
	if strings.Contains(host, "://") {
		return host
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if port != "" && !hostHasPort(host) {
		host = net.JoinHostPort(host, port)
	}
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + host
}

func hostHasPort(host string) bool {
	if strings.HasPrefix(host, "[") {
		_, _, err := net.SplitHostPort(host)
		return err == nil
	}
	return strings.Count(host, ":") == 1
}

func isLocalhostHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func requestPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

func matchesNoProxy(u *url.URL, raw string) bool {
	if raw = strings.TrimSpace(raw); raw == "" || u == nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return false
	}
	port := requestPort(u)
	hostIP := net.ParseIP(host)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if _, network, err := net.ParseCIDR(entry); err == nil {
			if hostIP != nil && network.Contains(hostIP) {
				return true
			}
			continue
		}
		pattern, patternPort, ok := splitHostPortPattern(entry)
		if !ok || pattern == "" {
			continue
		}
		if patternPort != "" && patternPort != port {
			continue
		}
		if ip := net.ParseIP(pattern); ip != nil {
			if hostIP != nil && ip.Equal(hostIP) {
				return true
			}
			continue
		}
		if matchesDomainPattern(host, pattern) {
			return true
		}
	}
	return false
}

// matchesSystemBypass evaluates Windows ProxyOverride and macOS proxy
// exception patterns.
func matchesSystemBypass(u *url.URL, bypass []string) bool {
	if len(bypass) == 0 || u == nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return false
	}
	port := requestPort(u)
	hostPort := host
	if u.Port() != "" || port != "" {
		hostPort = net.JoinHostPort(host, port)
	}
	hostIP := net.ParseIP(host)
	for _, entry := range bypass {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		switch entry {
		case "<local>":
			if !strings.Contains(host, ".") {
				return true
			}
			continue
		case "<loopback>":
			if isLocalhostHost(host) {
				return true
			}
			continue
		case "*":
			return true
		}
		if len(entry) >= 5 && strings.HasPrefix(entry, "<") && strings.HasSuffix(entry, ">") {
			// Unknown special tokens (for example Chrome's <-loopback>) are
			// ignored.
			continue
		}
		if network, ok := parseCIDRPattern(entry); ok {
			if hostIP != nil && network.Contains(hostIP) {
				return true
			}
			continue
		}
		if strings.ContainsAny(entry, "*?") {
			if wildcardMatch(entry, host) || wildcardMatch(entry, hostPort) {
				return true
			}
			continue
		}
		pattern, patternPort, ok := splitHostPortPattern(entry)
		if !ok || pattern == "" {
			continue
		}
		if patternPort != "" && patternPort != port {
			continue
		}
		if ip := net.ParseIP(pattern); ip != nil {
			if hostIP != nil && ip.Equal(hostIP) {
				return true
			}
			continue
		}
		if matchesDomainPattern(host, pattern) {
			return true
		}
	}
	return false
}

// splitHostPortPattern splits an optional port from a bypass pattern while
// leaving unbracketed IPv6 addresses intact.
func splitHostPortPattern(entry string) (host, port string, ok bool) {
	if strings.HasPrefix(entry, "[") {
		if h, p, err := net.SplitHostPort(entry); err == nil {
			return h, p, true
		}
		if strings.HasSuffix(entry, "]") {
			return entry[1 : len(entry)-1], "", true
		}
		return "", "", false
	}
	if strings.Count(entry, ":") == 1 {
		h, p, err := net.SplitHostPort(entry)
		if err != nil {
			return "", "", false
		}
		return h, p, true
	}
	return entry, "", true
}

// parseCIDRPattern parses standard CIDR notation plus the abbreviated IPv4
// form used by macOS proxy exceptions (for example "169.254/16").
func parseCIDRPattern(entry string) (*net.IPNet, bool) {
	if _, network, err := net.ParseCIDR(entry); err == nil {
		return network, true
	}
	ipPart, bits, ok := strings.Cut(entry, "/")
	if !ok || ipPart == "" || strings.Contains(ipPart, ":") {
		return nil, false
	}
	parts := strings.Split(ipPart, ".")
	if len(parts) == 0 || len(parts) >= 4 {
		return nil, false
	}
	for len(parts) < 4 {
		parts = append(parts, "0")
	}
	_, network, err := net.ParseCIDR(strings.Join(parts, ".") + "/" + bits)
	if err != nil {
		return nil, false
	}
	return network, true
}

func matchesDomainPattern(host, pattern string) bool {
	pattern = strings.TrimSuffix(pattern, ".")
	if pattern == "" {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		pattern = pattern[1:]
	}
	if strings.HasPrefix(pattern, ".") {
		return strings.HasSuffix(host, pattern)
	}
	return host == pattern || strings.HasSuffix(host, "."+pattern)
}

func wildcardMatch(pattern, value string) bool {
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}
