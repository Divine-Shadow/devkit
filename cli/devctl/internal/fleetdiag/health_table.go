package fleetdiag

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

// renderHealthTable is finite and leaves the existing streaming schema intact.
// Measured capacity requires a current typed observation. Planned phase budgets
// remain explicitly labeled decisions, with separately aged activity.
func renderHealthTable(output io.Writer, view View) error {
	w := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintf(w, "Fleet health %s complete=%t\nSTATION\tINTENT\tINHIBITED\tHOST\tWSL\tSSH\tLINUX-RAM\tLINUX-SWAP\tLINUX-DISK\tWIN-PHYS\tWIN-COMMIT\tPAGEFILE-POLICY\tASSIGNMENTS\tACTIVITY\tPHASE-DECISION\tPROFILE-SOURCE\tPROFILE-POOLS\tPAYLOAD-RAM\tPAYLOAD-A/F/K\tPAYLOAD-SWAP\tPAYLOAD-OOM-COUNTS\tPAYLOAD-PSI-AVG10\n", view.RefreshedAt.Format(time.RFC3339), view.Complete); err != nil {
		return err
	}
	for _, row := range view.Stations {
		memory, swap, disk := "unknown", "unknown", "unknown"
		windowsPhysical, windowsCommit, pagefilePolicy := "unknown", "unknown", "unknown"
		if value, ok := row.WindowsResources.Value.(fleetmode.WindowsResources); ok {
			windowsPhysical, windowsCommit = healthWindowsBytes(value.PhysicalAvailableBytes), healthWindowsBytes(value.CommitHeadroomBytes)
			if value.AutomaticManagedPagefile.State == "current" && value.AutomaticManagedPagefile.Value != nil {
				pagefilePolicy = "manual"
				if *value.AutomaticManagedPagefile.Value {
					pagefilePolicy = "auto"
				}
			}
		}
		if value, ok := row.Memory.Value.(Memory); ok && row.Memory.State == "current" {
			memory, swap = healthBytes(value.AvailableBytes), healthBytes(value.SwapFreeBytes)
		}
		if value, ok := row.Disk.Value.(Disk); ok && row.Disk.State == "current" {
			disk = healthBytes(value.AvailableBytes)
		}
		payloadRAM, payloadAFK, payloadSwap, payloadOOM, payloadPSI := payloadHealthSummaries(row.PayloadMemory)
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", row.Name, healthState(row.ModeIntent), healthState(row.RestartInhibition), healthState(row.HostObservation), healthState(row.WSLObservation), row.ConfiguredSSH.Outcome, memory, swap, disk, windowsPhysical, windowsCommit, pagefilePolicy, row.Assignments.State, row.Activity.State, resourceProfileSummary(row.ResourceProfiles), resourceProfileSourceSummary(row.ResourceProfiles), resourceProfilePoolsSummary(row.ResourceProfiles), payloadRAM, payloadAFK, payloadSwap, payloadOOM, payloadPSI); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "Unknown or absent coverage never means idle or available. Linux values describe the sampled Linux host, not Windows backing or a worker cgroup. Phase budgets are retained Scheduler decisions, not measured usage or spare capacity; source receipts do not imply approval. Payload columns are separate exact worker cgroups; anon/file/kernel can overlap, OOM values are cumulative scoped counters, and configured limits are separate from admitted class. Unsupported Source processes and installed entries remain unknown."); err != nil {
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

func healthWindowsBytes(value fleetmode.ResourceFact[uint64]) string {
	if value.State == "current" && value.Value != nil {
		return healthBytes(*value.Value)
	}
	if value.State == "stale" {
		return "stale"
	}
	return "unknown"
}
