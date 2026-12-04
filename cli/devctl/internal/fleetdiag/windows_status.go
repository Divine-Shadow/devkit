package fleetdiag

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
	"devkit/cli/devctl/internal/sshauthority"
)

// StatusBinding is installed configuration, not an inventory-name heuristic or
// a new service. It binds only the maintained four-station fleet-mode producer.
func loadStatusBindings(path string, names map[string]string, inventory []Station) (map[string]fleetmode.Station, error) {
	bindings := map[string]fleetmode.Station{}
	if path == "" {
		if len(names) > 0 {
			return nil, fmt.Errorf("fleetModeStations requires fleetModeConfigPath")
		}
		return bindings, nil
	}
	cfg, err := fleetmode.LoadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("fleet-mode status config: %w", err)
	}
	known := map[string]bool{}
	for _, s := range inventory {
		known[s.Name] = true
	}
	used := map[string]bool{}
	for inventoryName, producerName := range names {
		if !known[inventoryName] {
			return nil, fmt.Errorf("fleetModeStations names an unknown inventory station")
		}
		var selected *fleetmode.Station
		for i := range cfg.Stations {
			if strings.EqualFold(cfg.Stations[i].Name, producerName) {
				selected = &cfg.Stations[i]
				break
			}
		}
		if selected == nil || used[strings.ToLower(producerName)] {
			return nil, fmt.Errorf("fleetModeStations needs unique maintained producer names")
		}
		if !validTrustPath(selected.KnownHostsFile) {
			return nil, fmt.Errorf("fleet-mode known-host path cannot contain OpenSSH expansion tokens or controls")
		}
		bindings[inventoryName] = *selected
		used[strings.ToLower(producerName)] = true
	}
	return bindings, nil
}

type statusObservation struct {
	host, wsl, intent, inhibition Reading
	modeConsistent                bool
}
type statusReader func(context.Context, fleetmode.Station) statusObservation

func unknownStatus(detail string, station fleetmode.Station) statusObservation {
	host, wsl := Unknown(detail), Unknown(detail)
	host.Source = "fleet-mode Windows agent status"
	host.Endpoint = station.Host
	wsl.Source = "fleet-mode Windows agent status: HCS WSL systems and vmmemWSL"
	wsl.Endpoint = station.Host
	return statusObservation{host: host, wsl: wsl, intent: Unknown("recorded Windows mode unconfirmed"), inhibition: Unknown("restart inhibition unconfirmed")}
}

// Windows mode is checked before Linux; observations remain distinct facts.
func withWindowsStatus(linux Collector, bindings map[string]fleetmode.Station, read statusReader) Collector {
	return func(ctx context.Context, station Station) Row {
		return newModeGuard(bindings, read, "", nil).collector(linux)(ctx, station)
	}
}

func windowsStatusReader(timeout time.Duration) statusReader {
	return func(parent context.Context, station fleetmode.Station) statusObservation {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		observation := unknownStatus("fleet-mode status probe did not return a verified observation", station)
		authority, err := sshauthority.Package()
		if err != nil {
			return observation
		}
		// Reuse the maintained producer's exact fixed status verb and connection
		// geometry, while quoting its file value for OpenSSH's config parser.
		args, err := windowsStatusArguments(station)
		if err != nil {
			return observation
		}
		output, code, outcome := runConfiguredProbe(ctx, authority.Executable(), args...)
		now := time.Now().UTC()
		if (code != 0 && code != 1) || (outcome != "verified_exit" && outcome != "probe_failed") {
			observation.host.Outcome = outcome
			observation.wsl.Outcome = outcome
			observation.host.ObservedAt = &now
			observation.wsl.ObservedAt = &now
			return observation
		}
		return parseWindowsStatus(output, code, station, now)
	}
}

func windowsStatusArguments(station fleetmode.Station) ([]string, error) {
	return windowsAgentArguments(station, "status")
}

func windowsAgentArguments(station fleetmode.Station, verb string) ([]string, error) {
	if !validTrustPath(station.KnownHostsFile) {
		return nil, fmt.Errorf("invalid enrolled Windows trust path")
	}
	args, err := fleetmode.SSHArguments(station, verb)
	if err != nil {
		return nil, err
	}
	for i, arg := range args {
		if strings.HasPrefix(arg, "UserKnownHostsFile=") {
			args[i] = "UserKnownHostsFile=" + quoteSSHValue(station.KnownHostsFile)
		}
	}
	return args, nil
}

func parseWindowsStatus(output string, code int, station fleetmode.Station, now time.Time) statusObservation {
	observation := unknownStatus("invalid or unverified fleet-mode status result", station)
	// Pointer booleans reject a missing false field rather than inventing presence.
	var wire struct {
		Name             string `json:"name"`
		Hostname         string `json:"hostname"`
		WSLOff           *bool  `json:"wslOff"`
		Error            string `json:"error"`
		Mode             string `json:"mode"`
		ModeRecorded     *bool  `json:"modeRecorded"`
		RestartInhibited *bool  `json:"restartInhibited"`
	}
	decoder := json.NewDecoder(strings.NewReader(output))
	if decoder.Decode(&wire) != nil || decoder.Decode(new(any)) != io.EOF || !strings.EqualFold(wire.Hostname, station.ExpectedHostname) || !strings.EqualFold(wire.Name, station.Name) || wire.WSLOff == nil || (code != 0 && code != 1) || (code == 0 && wire.Error != "") || (code == 1 && wire.Error == "") {
		return observation
	}
	now = now.UTC()
	observation.host.State = "current"
	observation.host.Value = "responding"
	observation.host.Detail = "hostname-bound Windows status response"
	observation.host.Outcome = "verified_response"
	observation.host.ObservedAt = &now
	observation.wsl.ObservedAt = &now
	contradictory := wire.ModeRecorded != nil && ((*wire.ModeRecorded && wire.Mode != "vr") || (!*wire.ModeRecorded && wire.Mode == "vr"))
	supportedMode := wire.Mode == "vr" || wire.Mode == "compute"
	observation.modeConsistent = supportedMode && !contradictory
	if !contradictory && (wire.Mode == "vr" || wire.Mode == "compute") {
		observation.intent = Reading{State: "current", Source: "fleet-mode Windows recorded mode", ObservedAt: &now, Value: wire.Mode, Detail: "recorded intent, independently of observed WSL state"}
	}
	if contradictory {
		observation.intent = Unknown("contradictory Windows recorded-mode result")
	} else if !supportedMode {
		observation.intent = Unknown("unsupported or missing Windows recorded-mode state")
	}
	if wire.Error != "" {
		observation.wsl.Detail = "fleet-mode status returned a domain error; WSL observation is unconfirmed"
		observation.wsl.Outcome = "unconfirmed"
		return observation
	}
	if wire.RestartInhibited != nil {
		observation.inhibition = Reading{State: "current", Source: "fleet-mode Windows service/task inhibition observation", ObservedAt: &now, Value: *wire.RestartInhibited}
	}
	observation.wsl.State = "current"
	observation.wsl.Outcome = "verified_observation"
	if *wire.WSLOff {
		observation.wsl.Value = "off"
		observation.wsl.Detail = "no HCS WSL systems and no vmmemWSL observed"
	} else {
		observation.wsl.Value = "present"
		observation.wsl.Detail = "HCS WSL system or vmmemWSL present; distro readiness and compute availability unclassified"
	}
	return observation
}
