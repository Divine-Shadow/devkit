package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const nativeBindingPublishArgument = "__fleet-diagnostics-native-binding"

// NativeBindingPublishMain runs only inside the bounded self-helper. Public
// event data cannot choose these configured file paths or any executable.
func NativeBindingPublishMain(args []string, stdin io.Reader, stdout io.Writer) (bool, int) {
	if len(args) == 0 || args[0] != nativeBindingPublishArgument {
		return false, 0
	}
	if len(args) != 4 {
		return true, 2
	}
	data, err := io.ReadAll(io.LimitReader(stdin, 8193))
	if err != nil || len(data) > 8192 {
		return true, 1
	}
	var input nativeBindingInput
	now := time.Now()
	if decodeNativeJSON(data, &input) != nil || !input.valid(now) {
		return true, 1
	}
	return true, updatePublicationFile(args[1], stdout, func(current []byte) ([]byte, error) {
		if _, err := parsePublication(current, time.Now()); err != nil {
			return nil, err
		}
		var document map[string]json.RawMessage
		if json.Unmarshal(current, &document) != nil {
			return nil, fmt.Errorf("invalid publication")
		}
		rows, _, err := normalizeNativeBindings(document["nativeActivityBindings"], time.Now())
		if err != nil {
			return nil, err
		}
		existing, exists := rows[input.allocation().key()]
		needPin := input.Operation == "bind"
		if input.Operation == "retire" && (!exists || existing.Association != input.Association) {
			at, _ := sourceTime(input.Association.AssociatedAt, time.Now())
			before, _ := sourceTime(existing.Association.AssociatedAt, time.Now())
			needPin = !exists || at.After(before)
		}
		var pin *currentWorkerBinding
		if needPin {
			pin, err = loadNativeReceivingPin(args[2], args[3], input)
			if err != nil {
				return nil, err
			}
		}
		if err := mergeNativeBinding(document, input, pin, time.Now()); err != nil {
			return nil, err
		}
		if len(document["schedulerUpdatedAt"]) == 0 {
			document["schedulerUpdatedAt"] = document["generatedAt"]
		}
		document["generatedAt"], _ = json.Marshal(time.Now().UTC().Format(time.RFC3339Nano))
		result, err := json.Marshal(document)
		if err != nil || len(result) > publicationLimit {
			return nil, fmt.Errorf("native publication exceeds bounds")
		}
		return result, nil
	})
}

func loadNativeReceivingPin(path, inventoryPath string, input nativeBindingInput) (*currentWorkerBinding, error) {
	inventory, err := readRegularPublicationFile(inventoryPath)
	if err != nil {
		return nil, err
	}
	stations, err := LoadInventory(bytes.NewReader(inventory))
	if err != nil {
		return nil, err
	}
	raw, err := readRegularPublicationFile(path)
	if err != nil {
		return nil, err
	}
	bindings, err := parseCurrentWorkerBindings(raw, stations)
	if err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		if binding.WorkerIdentity == input.allocation().WorkerIdentity {
			selected := binding
			return &selected, nil
		}
	}
	return nil, fmt.Errorf("native receiving pin unavailable")
}

// PublishNativeMain is the owning carrier's fixed association-only entry. Its
// entire stdin/file/lock/merge operation runs in a managed bounded child.
func PublishNativeMain(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		return cliError(stderr, "usage: devkit fleet-observations publish-native-binding < INPUT_JSON")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return cliError(stderr, "configuration unavailable")
	}
	cfg, err := LoadConfig(filepath.Join(dir, "devkit", "fleet-diagnostics.json"))
	if err != nil || cfg.PublicationPath == "" {
		return cliError(stderr, "configured publicationPath required")
	}
	executable, err := os.Executable()
	if err != nil {
		return cliError(stderr, "publication helper unavailable")
	}
	command := exec.Command(executable, nativeBindingPublishArgument, cfg.PublicationPath, cfg.CurrentWorkerBindingsPath, cfg.InventoryPath)
	command.Stdin = stdin
	if _, err = readRegularBytesCommand(ctx, command); err != nil {
		return cliError(stderr, "native association publication unavailable")
	}
	fmt.Fprintln(stdout, "Native association lifecycle updated; no activity inferred")
	return 0
}
