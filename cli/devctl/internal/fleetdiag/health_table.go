package fleetdiag

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"
)

// renderHealthTable is finite and leaves the existing streaming schema intact.
// A number is shown only for a current typed observation, never for unknown data.
func renderHealthTable(output io.Writer, view View) error {
	w := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintf(w, "Fleet health %s complete=%t\nSTATION\tINTENT\tINHIBITED\tHOST\tWSL\tSSH\tRAM-AVAILABLE\tSWAP-FREE\tDISK-FREE\tASSIGNMENTS\tACTIVITY\n", view.RefreshedAt.Format(time.RFC3339), view.Complete); err != nil {
		return err
	}
	for _, row := range view.Stations {
		memory, swap, disk := "unknown", "unknown", "unknown"
		if value, ok := row.Memory.Value.(Memory); ok && row.Memory.State == "current" {
			memory, swap = healthBytes(value.AvailableBytes), healthBytes(value.SwapFreeBytes)
		}
		if value, ok := row.Disk.Value.(Disk); ok && row.Disk.State == "current" {
			disk = healthBytes(value.AvailableBytes)
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", row.Name, healthState(row.ModeIntent), healthState(row.RestartInhibition), healthState(row.HostObservation), healthState(row.WSLObservation), row.ConfiguredSSH.Outcome, memory, swap, disk, row.Assignments.State, row.Activity.State); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "Unknown or absent coverage never means idle or available. Linux values describe the sampled Linux host, not Windows backing or a worker cgroup."); err != nil {
		return err
	}
	return w.Flush()
}

func healthState(reading Reading) string {
	if reading.State == "current" {
		if value, ok := reading.Value.(string); ok {
			return value
		}
	}
	if reading.State == "current" {
		if value, ok := reading.Value.(bool); ok {
			return fmt.Sprint(value)
		}
	}
	return reading.State
}

func healthBytes(value uint64) string { return fmt.Sprintf("%.2fGiB", float64(value)/(1<<30)) }
