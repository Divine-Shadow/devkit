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
	Operation string             `json:"operation"`
	Kind      string             `json:"kind,omitempty"`
	Path      string             `json:"path,omitempty"`
	Source    string             `json:"source,omitempty"`
	VHD       *VHDBackingBinding `json:"vhd,omitempty"`
}
type resourceNativeResponse struct {
	Pages      *performancePages `json:"pages,omitempty"`
	ObservedAt string            `json:"observedAt,omitempty"`
	Volume     *BackingVolume    `json:"volume,omitempty"`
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
	if !ok {
		return 1
	}
	if json.NewEncoder(stdout).Encode(response) != nil {
		return 1
	}
	return 0
}

func readNativeResource(parent context.Context, request resourceNativeRequest) (resourceNativeResponse, bool) {
	var response resourceNativeResponse
	if parent.Err() != nil {
		return response, false
	}
	executable, err := os.Executable()
	if err != nil {
		return response, false
	}
	input, err := json.Marshal(request)
	if err != nil {
		return response, false
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	cmd := exec.Command(executable, resourceNativeFlag)
	hideResourceWindow(cmd)
	cmd.Stdin = bytes.NewReader(input)
	data, failed := runResourceProcess(ctx, cmd, time.Second)
	if !decodeResourceJSON(data, &response) {
		return resourceNativeResponse{}, failed
	}
	return response, failed
}
