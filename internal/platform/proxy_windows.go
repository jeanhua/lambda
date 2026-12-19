//go:build windows

package platform

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

const internetSettingsRegistryPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// readSystemProxyConfig reads the current user's WinINET (Internet Options)
// proxy settings. Browsers such as Chrome and Edge honor the same registry
// values, while Go's net/http.ProxyFromEnvironment only reads environment
// variables.
func readSystemProxyConfig() systemProxyConfig {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		return systemProxyConfig{}
	}
	defer key.Close()

	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return systemProxyConfig{}
	}
	server, _, exists, err := readRegistryString(key, "ProxyServer")
	if err != nil || !exists || strings.TrimSpace(server) == "" {
		return systemProxyConfig{}
	}
	override, _, _, _ := readRegistryString(key, "ProxyOverride")
	return parseWindowsProxyConfig(server, override)
}
