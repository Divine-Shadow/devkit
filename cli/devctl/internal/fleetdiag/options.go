package fleetdiag

import (
	"fmt"
	"strings"
)

const diagnosticsUsage = "usage: devkit fleet-diagnostics [--once|--watch|--snapshot|--table] [--station NAME]..."

type viewOptions struct {
	watch    bool
	format   string
	stations []string
}

func parseViewOptions(args []string, terminal bool) (viewOptions, error) {
	result := viewOptions{watch: terminal, format: "stream"}
	if terminal {
		result.format = "terminal"
	}
	modeSeen := false
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--once", "--watch", "--snapshot", "--table":
			if modeSeen {
				return result, fmt.Errorf("%s", diagnosticsUsage)
			}
			modeSeen = true
			result.watch = arg == "--watch"
			if arg == "--snapshot" {
				result.format = "snapshot"
			}
			if arg == "--table" {
				result.format = "table"
			}
		case "--station":
			i++
			if i >= len(args) {
				return result, fmt.Errorf("%s", diagnosticsUsage)
			}
			name := args[i]
			if !safeName(name) || seen[name] {
				return result, fmt.Errorf("station names must be valid and unique")
			}
			seen[name] = true
			result.stations = append(result.stations, name)
		default:
			return result, fmt.Errorf("unknown argument %q; %s", arg, diagnosticsUsage)
		}
	}
	return result, nil
}

func selectStations(inventory []Station, names []string) ([]Station, error) {
	if len(names) == 0 {
		return inventory, nil
	}
	selected := map[string]bool{}
	for _, name := range names {
		selected[name] = true
	}
	result := make([]Station, 0, len(names))
	for _, station := range inventory {
		if selected[station.Name] {
			result = append(result, station)
			delete(selected, station.Name)
		}
	}
	if len(selected) > 0 {
		// Follow argument order in errors instead of random map order.
		missing := []string{}
		for _, name := range names {
			if selected[name] {
				missing = append(missing, name)
			}
		}
		return nil, fmt.Errorf("unknown inventory station: %s", strings.Join(missing, ", "))
	}
	return result, nil
}
