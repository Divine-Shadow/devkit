//go:build !windows

package fleetmode

import "os/exec"

func observeNativeResource(resourceNativeRequest) (resourceNativeResponse, bool) {
	return resourceNativeResponse{}, false
}
func hideResourceWindow(*exec.Cmd) {}
