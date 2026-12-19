//go:build !windows && !darwin

package platform

// readSystemProxyConfig has no portable implementation on other platforms;
// proxy environment variables are still honored by HTTPProxyFunc.
func readSystemProxyConfig() systemProxyConfig {
	return systemProxyConfig{}
}
