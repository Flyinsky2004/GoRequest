//go:build !darwin

package capture

func platformOSVersion() string {
	return "unknown"
}
