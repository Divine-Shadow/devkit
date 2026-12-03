//go:build !linux

package fleetdiag

import "fmt"

func lockPublication(path string) (func(), error) {
	return nil, fmt.Errorf("automatic worker publication requires the supported Linux tools lane")
}
