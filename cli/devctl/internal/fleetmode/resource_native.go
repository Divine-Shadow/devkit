package fleetmode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"time"
)

const resourceNativeFlag = "--internal-resource-native-only"

type resourceNativeRequest struct {
	BindingObservedAt string             `json:"bindingObservedAt,omitempty"`
	Operation         string             `json:"operation"`
	Kind              string             `json:"kind,omitempty"`
	Path              string             `json:"path,omitempty"`
	Source            string             `json:"source,omitempty"`
	VHD               *VHDBackingBinding `json:"vhd,omitempty"`
}
type resourceNativeResponse struct {
	Diagnostic *ResourceDiagnostic `json:"diagnostic,omitempty"`
	Pages      *performancePages   `json:"pages,omitempty"`
	ObservedAt string              `json:"observedAt,omitempty"`
	Volume     *BackingVolume      `json:"volume,omitempty"`
}

// Every potentially blocking native call lives in this fixed same-image child.
// No executable, command, credential or WSL operation is accepted on its input.
func resourceNativeMain(stdout io.Writer) int {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 8193))
	var request resourceNativeRequest
	if err != nil || len(data) > 8192 || !decodeResourceJSON(data, &request) {
		return 2
	}
	response, ok := observeNativeResource(request)
	if json.NewEncoder(stdout).Encode(response) != nil {
		return 1
	}
	if !ok {
		return 1
	}
	return 0
}

func readNativeResource(parent context.Context, request resourceNativeRequest) (resourceNativeResponse, bool) {
	if parent.Err() != nil {
		return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "helper_launch", HelperOutcome: "context_done", CleanupOutcome: "settled"}}, false
	}
	executable, err := os.Executable()
	if err != nil {
		return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "helper_launch", HelperOutcome: "executable_lookup_failed", CleanupOutcome: "settled"}}, false
	}
	input, err := json.Marshal(request)
	if err != nil {
		return resourceNativeResponse{Diagnostic: &ResourceDiagnostic{Stage: "helper_request", HelperOutcome: "request_encoding_failed", CleanupOutcome: "settled"}}, false
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	cmd := exec.Command(executable, resourceNativeFlag)
	hideResourceWindow(cmd)
	cmd.Stdin = bytes.NewReader(input)
	result := runResourceProcessDetailed(ctx, cmd, time.Second)
	return decodeNativeResourceResult(result), result.cleanupFailed
}

func decodeNativeResourceResult(result resourceProcessResult) resourceNativeResponse {
	var response resourceNativeResponse
	if !decodeResourceJSON(result.data, &response) {
		diagnostic := *result.diagnostic
		if diagnostic.HelperOutcome == "verified_exit" {
			diagnostic.Stage = "helper_reply"
			diagnostic.HelperOutcome = "invalid_reply"
		}
		return resourceNativeResponse{Diagnostic: &diagnostic}
	}
	if response.Diagnostic == nil && ((response.Pages == nil && response.Volume == nil) || (response.Pages != nil && response.Volume != nil)) {
		diagnostic := *result.diagnostic
		if diagnostic.HelperOutcome == "verified_exit" {
			diagnostic.Stage = "helper_reply"
			diagnostic.HelperOutcome = "invalid_reply"
		}
		return resourceNativeResponse{Diagnostic: &diagnostic}
	}
	if response.Diagnostic != nil {
		diagnostic := *response.Diagnostic
		diagnostic.HelperOutcome = result.diagnostic.HelperOutcome
		diagnostic.HelperExitCode = result.diagnostic.HelperExitCode
		diagnostic.CleanupOutcome = result.diagnostic.CleanupOutcome
		response.Diagnostic = &diagnostic
	} else if result.diagnostic.HelperOutcome != "verified_exit" || result.cleanupFailed {
		diagnostic := *result.diagnostic
		response.Diagnostic = &diagnostic
	}
	if response.Diagnostic != nil {
		response.Pages = nil
		response.Volume = nil
	}
	return response
}

func nativeVolumeObservation(request resourceNativeRequest, response resourceNativeResponse) BackingVolume {
	if response.Volume != nil && response.Diagnostic == nil {
		return *response.Volume
	}
	value := unknownBackingVolume(request.Kind, request.Path, request.Source, "qualified local handle-bound volume unavailable")
	if request.Kind == "pagefile" {
		value.IdentityScope = "cim_path_os_volume"
		value.BindingObservedAt = request.BindingObservedAt
	}
	value.Diagnostic = response.Diagnostic
	return value
}
