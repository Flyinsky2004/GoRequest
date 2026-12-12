//go:build darwin

package capture

import (
	"sync"

	"golang.org/x/sys/unix"
)

var darwinOSVersion = sync.OnceValue(func() string {
	v, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return "unknown"
	}
	return sanitizeVersionToken(v)
})

func platformOSVersion() string {
	return darwinOSVersion()
}
