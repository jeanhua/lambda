//go:build darwin

package platform

import "os/exec"

// readSystemProxyConfig reads the current System Configuration proxy settings
// through scutil. Browsers on macOS use the same system settings, while Go's
// net/http.ProxyFromEnvironment only reads environment variables.
func readSystemProxyConfig() systemProxyConfig {
	out, err := exec.Command("/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return systemProxyConfig{}
	}
	return parseDarwinProxyOutput(string(out))
}
