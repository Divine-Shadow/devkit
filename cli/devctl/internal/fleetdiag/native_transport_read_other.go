//go:build !linux

package fleetdiag

import (
	"fmt"
	"os"
)

// The owner-operated Controller route is Linux-only. Unsupported hosts refuse
// this optional mode rather than weaken final-component no-follow guarantees.
func openNativeTransportPublicFile(path string) (*os.File, error) {
	return nil, fmt.Errorf("fixed Controller public-result receiving requires Linux")
}
