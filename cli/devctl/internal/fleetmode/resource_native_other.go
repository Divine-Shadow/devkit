//go:build !windows

package fleetmode

import "os/exec"

func observeNativeResource(resourceNativeRequest) (resourceNativeResponse, bool) {
	return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "platform_unsupported"}}, false
}
func hideResourceWindow(*exec.Cmd) {}
