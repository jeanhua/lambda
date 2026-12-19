package platform

import (
	"net/http"
	"net/url"
	"reflect"
	"testing"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return u
}

func proxyString(t *testing.T, u *url.URL, fn func(*url.URL) (*url.URL, error)) (string, error) {
	t.Helper()
	proxy, err := fn(u)
	if err != nil {
		return "", err
	}
	if proxy == nil {
		return "", nil
	}
	return proxy.String(), nil
}

func TestParseProxyURL(t *testing.T) {
	tests := []struct {
		name          string
		raw           string
		defaultScheme string
		want          string
		wantErr       bool
	}{
		{name: "host and port", raw: "127.0.0.1:7897", defaultScheme: "http", want: "http://127.0.0.1:7897"},
		{name: "http url", raw: "http://127.0.0.1:7897", defaultScheme: "http", want: "http://127.0.0.1:7897"},
		{name: "https url", raw: "https://proxy.example:8443", defaultScheme: "http", want: "https://proxy.example:8443"},
		{name: "socks5 url", raw: "socks5://127.0.0.1:1080", defaultScheme: "http", want: "socks5://127.0.0.1:1080"},
		{name: "socks alias", raw: "socks://127.0.0.1:1080", defaultScheme: "http", want: "socks5://127.0.0.1:1080"},
		{name: "socks4 alias", raw: "socks4://127.0.0.1:1080", defaultScheme: "http", want: "socks5://127.0.0.1:1080"},
		{name: "socks5h url", raw: "socks5h://[::1]:1080", defaultScheme: "http", want: "socks5h://[::1]:1080"},
		{name: "with credentials", raw: "user:pass@127.0.0.1:7897", defaultScheme: "http", want: "http://user:pass@127.0.0.1:7897"},
		{name: "ipv6", raw: "[::1]:7897", defaultScheme: "http", want: "http://[::1]:7897"},
		{name: "empty", raw: "  ", defaultScheme: "http", wantErr: true},
		{name: "missing host", raw: "http://", defaultScheme: "http", wantErr: true},
		{name: "unsupported scheme", raw: "ftp://proxy.example:21", defaultScheme: "http", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseProxyURL(tt.raw, tt.defaultScheme)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseProxyURL(%q) = %v, want error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseProxyURL(%q): %v", tt.raw, err)
			}
			if got.String() != tt.want {
				t.Fatalf("parseProxyURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestProxyFromEnvironment(t *testing.T) {
	env := envProxyConfig{
		httpProxy:  "http://127.0.0.1:7890",
		httpsProxy: "http://127.0.0.1:7891",
		allProxy:   "http://127.0.0.1:7892",
		noProxy:    "localhost,internal.example,.corp.example,10.0.0.0/8,*.sub.example,example.org:8443",
	}
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "https uses HTTPS_PROXY", url: "https://go.dev/dl/", want: "http://127.0.0.1:7891"},
		{name: "http uses HTTP_PROXY", url: "http://example.com/", want: "http://127.0.0.1:7890"},
		{name: "no_proxy exact", url: "https://internal.example/", want: ""},
		{name: "no_proxy subdomain", url: "https://api.internal.example/", want: ""},
		{name: "leading dot matches subdomains", url: "https://x.corp.example/", want: ""},
		{name: "leading dot excludes apex", url: "https://corp.example/", want: "http://127.0.0.1:7891"},
		{name: "wildcard subdomain", url: "https://foo.sub.example/", want: ""},
		{name: "wildcard subdomain excludes apex", url: "https://sub.example/", want: "http://127.0.0.1:7891"},
		{name: "cidr", url: "https://10.1.2.3/", want: ""},
		{name: "port match", url: "https://example.org:8443/", want: ""},
		{name: "port mismatch", url: "https://example.org/", want: "http://127.0.0.1:7891"},
		{name: "localhost bypass", url: "https://localhost:8443/", want: ""},
		{name: "loopback ipv4 bypass", url: "https://127.0.0.1/", want: ""},
		{name: "loopback ipv6 bypass", url: "https://[::1]/", want: ""},
		{name: "non-http scheme", url: "ftp://example.com/", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := proxyString(t, mustURL(t, tt.url), func(u *url.URL) (*url.URL, error) {
				return proxyFromEnvironment(u, env)
			})
			if err != nil {
				t.Fatalf("proxyFromEnvironment: %v", err)
			}
			if got != tt.want {
				t.Fatalf("proxy = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProxyFromEnvironmentAllProxyAndEdgeCases(t *testing.T) {
	allOnly := envProxyConfig{allProxy: "socks5://127.0.0.1:1080"}
	for _, raw := range []string{"https://go.dev/", "http://example.com/"} {
		got, err := proxyString(t, mustURL(t, raw), func(u *url.URL) (*url.URL, error) {
			return proxyFromEnvironment(u, allOnly)
		})
		if err != nil || got != "socks5://127.0.0.1:1080" {
			t.Fatalf("ALL_PROXY for %s = %q, %v", raw, got, err)
		}
	}

	// With only HTTP_PROXY configured, HTTPS requests stay direct instead of
	// falling back to the system proxy.
	mixed := envProxyConfig{httpsProxy: "http://127.0.0.1:7891"}
	got, err := proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return resolveProxy(u, mixed, systemProxyConfig{httpsProxy: "http://127.0.0.1:9999"})
	})
	if err != nil || got != "http://127.0.0.1:7891" {
		t.Fatalf("env precedence = %q, %v", got, err)
	}
	httpOnly := envProxyConfig{httpProxy: "http://127.0.0.1:7890"}
	got, err = proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return resolveProxy(u, httpOnly, systemProxyConfig{httpsProxy: "http://127.0.0.1:9999"})
	})
	if err != nil || got != "" {
		t.Fatalf("HTTP_PROXY-only HTTPS should stay direct, got %q, %v", got, err)
	}

	malformed := envProxyConfig{httpsProxy: "http://"}
	got, err = proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromEnvironment(u, malformed)
	})
	if err != nil || got != "" {
		t.Fatalf("malformed proxy should be ignored, got %q, %v", got, err)
	}

	wildcard := envProxyConfig{httpsProxy: "http://127.0.0.1:7891", noProxy: "*"}
	got, err = proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromEnvironment(u, wildcard)
	})
	if err != nil || got != "" {
		t.Fatalf("NO_PROXY=* = %q, %v", got, err)
	}

	cgi := envProxyConfig{httpProxy: "http://127.0.0.1:7890", httpsProxy: "http://127.0.0.1:7891", cgi: true}
	if _, err := proxyFromEnvironment(mustURL(t, "http://example.com/"), cgi); err == nil {
		t.Fatalf("CGI HTTP_PROXY request should fail")
	}
	got, err = proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromEnvironment(u, cgi)
	})
	if err != nil || got != "http://127.0.0.1:7891" {
		t.Fatalf("CGI HTTPS_PROXY = %q, %v", got, err)
	}
}

func TestProxyFromEnvironmentIPv6NoProxy(t *testing.T) {
	env := envProxyConfig{
		httpsProxy: "http://127.0.0.1:7891",
		noProxy:    "[2001:db8::1],2001:db8:2::/32",
	}
	got, err := proxyString(t, mustURL(t, "https://[2001:db8::1]/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromEnvironment(u, env)
	})
	if err != nil || got != "" {
		t.Fatalf("IPv6 exact bypass = %q, %v", got, err)
	}
	got, err = proxyString(t, mustURL(t, "https://[2001:db8:2::5]/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromEnvironment(u, env)
	})
	if err != nil || got != "" {
		t.Fatalf("IPv6 CIDR bypass = %q, %v", got, err)
	}
	got, err = proxyString(t, mustURL(t, "https://[2001:db9::1]/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromEnvironment(u, env)
	})
	if err != nil || got != "http://127.0.0.1:7891" {
		t.Fatalf("IPv6 non-bypass = %q, %v", got, err)
	}
}

func TestParseWindowsProxyConfig(t *testing.T) {
	tests := []struct {
		name       string
		server     string
		override   string
		wantHTTP   string
		wantHTTPS  string
		wantBypass []string
	}{
		{
			name:       "single server applies to all protocols",
			server:     "127.0.0.1:7897",
			override:   "localhost;127.*;192.168.*;*.local;<local>",
			wantHTTP:   "http://127.0.0.1:7897",
			wantHTTPS:  "http://127.0.0.1:7897",
			wantBypass: []string{"localhost", "127.*", "192.168.*", "*.local", "<local>"},
		},
		{
			name:      "per protocol entries",
			server:    "http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892",
			wantHTTP:  "http://127.0.0.1:7890",
			wantHTTPS: "http://127.0.0.1:7891",
		},
		{
			name:      "socks fallback",
			server:    "socks=127.0.0.1:1080",
			wantHTTP:  "socks5://127.0.0.1:1080",
			wantHTTPS: "socks5://127.0.0.1:1080",
		},
		{
			name:      "https falls back to http entry",
			server:    "http=127.0.0.1:7890",
			wantHTTP:  "http://127.0.0.1:7890",
			wantHTTPS: "http://127.0.0.1:7890",
		},
		{
			name:      "http does not use https-only entry",
			server:    "https=127.0.0.1:7891",
			wantHTTP:  "",
			wantHTTPS: "http://127.0.0.1:7891",
		},
		{
			name:      "spaces and explicit scheme preserved",
			server:    " http = 127.0.0.1:7890 ; https = socks5://127.0.0.1:1080 ",
			wantHTTP:  "http://127.0.0.1:7890",
			wantHTTPS: "socks5://127.0.0.1:1080",
		},
		{
			name:       "empty server keeps bypass",
			server:     "  ",
			override:   "localhost",
			wantBypass: []string{"localhost"},
		},
		{
			name:     "malformed entries ignored",
			server:   "=;http=;https",
			override: ";;  ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := parseWindowsProxyConfig(tt.server, tt.override)
			if cfg.httpProxy != tt.wantHTTP || cfg.httpsProxy != tt.wantHTTPS {
				t.Fatalf("parseWindowsProxyConfig(%q) = http %q / https %q, want %q / %q",
					tt.server, cfg.httpProxy, cfg.httpsProxy, tt.wantHTTP, tt.wantHTTPS)
			}
			if len(tt.wantBypass) == 0 {
				if len(cfg.bypass) != 0 {
					t.Fatalf("bypass = %v, want empty", cfg.bypass)
				}
			} else if !reflect.DeepEqual(cfg.bypass, tt.wantBypass) {
				t.Fatalf("bypass = %v, want %v", cfg.bypass, tt.wantBypass)
			}
		})
	}
}

func TestProxyFromSystem(t *testing.T) {
	cfg := systemProxyConfig{
		httpProxy:  "http://127.0.0.1:7890",
		httpsProxy: "http://127.0.0.1:7891",
		bypass: []string{
			"localhost", "127.*", "192.168.*", "*.local", "<local>", "169.254/16", "example.org:8443",
		},
	}
	tests := []struct {
		name       string
		url        string
		noProxyEnv string
		want       string
	}{
		{name: "https", url: "https://go.dev/dl/", want: "http://127.0.0.1:7891"},
		{name: "http", url: "http://example.com/", want: "http://127.0.0.1:7890"},
		{name: "localhost bypass", url: "https://localhost/", want: ""},
		{name: "wildcard ipv4 bypass", url: "http://127.0.0.1:8080/", want: ""},
		{name: "loopback ipv6 bypass", url: "https://[::1]/", want: ""},
		{name: "private wildcard bypass", url: "http://192.168.1.20/", want: ""},
		{name: "suffix wildcard bypass", url: "http://printer.local/", want: ""},
		{name: "local intranet bypass", url: "http://intranet/", want: ""},
		{name: "cidr bypass", url: "http://169.254.5.6/", want: ""},
		{name: "port specific bypass", url: "https://example.org:8443/", want: ""},
		{name: "port specific non-match", url: "https://example.org/", want: "http://127.0.0.1:7891"},
		{name: "no_proxy env bypass", url: "https://go.dev/", noProxyEnv: "go.dev", want: ""},
		{name: "no_proxy env other host", url: "https://example.com/", noProxyEnv: "go.dev", want: "http://127.0.0.1:7891"},
		{name: "non-http scheme", url: "ftp://example.com/", want: ""},
		{name: "unknown special token ignored", url: "http://example.com/", want: "http://127.0.0.1:7890"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := cfg
			if tt.name == "unknown special token ignored" {
				local.bypass = append(append([]string{}, cfg.bypass...), "<-loopback>")
			}
			got, err := proxyString(t, mustURL(t, tt.url), func(u *url.URL) (*url.URL, error) {
				return proxyFromSystem(u, local, tt.noProxyEnv)
			})
			if err != nil {
				t.Fatalf("proxyFromSystem: %v", err)
			}
			if got != tt.want {
				t.Fatalf("proxy = %q, want %q", got, tt.want)
			}
		})
	}

	if got, err := proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromSystem(u, systemProxyConfig{}, "")
	}); err != nil || got != "" {
		t.Fatalf("empty system config = %q, %v", got, err)
	}
	if got, err := proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return proxyFromSystem(u, systemProxyConfig{httpsProxy: "http://"}, "")
	}); err != nil || got != "" {
		t.Fatalf("invalid system proxy = %q, %v", got, err)
	}
}

func TestResolveProxySystemFallbackAndNoProxy(t *testing.T) {
	sys := systemProxyConfig{httpsProxy: "http://127.0.0.1:7897"}
	got, err := proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return resolveProxy(u, envProxyConfig{}, sys)
	})
	if err != nil || got != "http://127.0.0.1:7897" {
		t.Fatalf("system fallback = %q, %v", got, err)
	}
	got, err = proxyString(t, mustURL(t, "https://go.dev/"), func(u *url.URL) (*url.URL, error) {
		return resolveProxy(u, envProxyConfig{noProxy: "go.dev"}, sys)
	})
	if err != nil || got != "" {
		t.Fatalf("NO_PROXY-only bypass = %q, %v", got, err)
	}
	got, err = proxyString(t, mustURL(t, "https://example.com/"), func(u *url.URL) (*url.URL, error) {
		return resolveProxy(u, envProxyConfig{noProxy: "go.dev"}, sys)
	})
	if err != nil || got != "http://127.0.0.1:7897" {
		t.Fatalf("NO_PROXY-only non-match = %q, %v", got, err)
	}
}

func TestParseDarwinProxyOutput(t *testing.T) {
	sample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7891
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 0
  SOCKSProxy : 127.0.0.1
  SOCKSPort : 1080
}`
	cfg := parseDarwinProxyOutput(sample)
	if cfg.httpProxy != "http://127.0.0.1:7890" || cfg.httpsProxy != "http://127.0.0.1:7891" {
		t.Fatalf("parseDarwinProxyOutput = %+v", cfg)
	}
	if !reflect.DeepEqual(cfg.bypass, []string{"*.local", "169.254/16"}) {
		t.Fatalf("bypass = %v", cfg.bypass)
	}

	socksOnly := parseDarwinProxyOutput(`<dictionary> {
  SOCKSEnable : 1
  SOCKSProxy : 127.0.0.1
  SOCKSPort : 1080
}`)
	if socksOnly.httpProxy != "socks5://127.0.0.1:1080" || socksOnly.httpsProxy != "socks5://127.0.0.1:1080" {
		t.Fatalf("socks-only = %+v", socksOnly)
	}

	httpsOnly := parseDarwinProxyOutput(`<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 1
  HTTPSProxy : ::1
  HTTPSPort : 8443
}`)
	if httpsOnly.httpProxy != "" || httpsOnly.httpsProxy != "http://[::1]:8443" {
		t.Fatalf("https-only IPv6 = %+v", httpsOnly)
	}

	if empty := parseDarwinProxyOutput(""); empty.httpProxy != "" || empty.httpsProxy != "" || len(empty.bypass) != 0 {
		t.Fatalf("empty output = %+v", empty)
	}
}

func TestHTTPProxyFuncReadsEnvironment(t *testing.T) {
	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
	req, err := http.NewRequest(http.MethodGet, "https://go.dev/dl/?mode=json&include=all", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := HTTPProxyFunc()(req)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7897" {
		t.Fatalf("HTTPProxyFunc = %v, %v", got, err)
	}

	clearProxyEnv(t)
	t.Setenv("https_proxy", "http://127.0.0.1:7896")
	got, err = HTTPProxyFunc()(req)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7896" {
		t.Fatalf("lowercase proxy env = %v, %v", got, err)
	}

	clearProxyEnv(t)
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "*")
	// A NO_PROXY-only environment bypasses both env and system proxies.
	got, err = HTTPProxyFunc()(req)
	if err != nil || got != nil {
		t.Fatalf("NO_PROXY=* = %v, %v", got, err)
	}
}

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD",
	} {
		t.Setenv(key, "")
	}
}
