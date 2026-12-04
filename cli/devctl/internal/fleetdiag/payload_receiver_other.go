//go:build !linux

package fleetdiag

import "fmt"

func inspectImmutableReceiver(string) (receiverQualification, error) {
	return receiverQualification{}, fmt.Errorf("fixed immutable host receiver qualification is unavailable on this platform")
}
