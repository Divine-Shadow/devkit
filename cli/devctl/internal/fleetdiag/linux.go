package fleetdiag

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"devkit/cli/devctl/internal/execx"
	"devkit/cli/devctl/internal/sshauthority"
)

// The remote reader uses existing Linux telemetry interfaces, not a new service.
// The fixed script has no inventory interpolation and performs no write/repair.
const linuxRead = `export LC_ALL=C
printf 'HOST\n'; hostname
printf 'TIME\n'; date -u +%s
printf 'MEM\n'; cat /proc/meminfo
printf 'PSI\n'; cat /proc/pressure/memory 2>/dev/null
printf 'DISK\n'; df -Pk /
`

type Memory struct {
	TotalBytes        uint64   `json:"totalBytes"`
	AvailableBytes    uint64   `json:"availableBytes"`
	SwapTotalBytes    uint64   `json:"swapTotalBytes"`
	SwapFreeBytes     uint64   `json:"swapFreeBytes"`
	PressureSomeAvg10 *float64 `json:"pressureSomeAvg10,omitempty"`
}

type Disk struct {
	Mount          string `json:"mount"`
	TotalBytes     uint64 `json:"totalBytes"`
	AvailableBytes uint64 `json:"availableBytes"`
}

func LinuxCollector(timeout, staleAfter time.Duration, stationKnownHosts string) Collector {
	return func(ctx context.Context, s Station) Row {
		row := emptyRow(s.Name)
		if net.ParseIP(s.Host) == nil || !safeName(s.User) || !safeName(s.Hostname) || !filepath.IsAbs(s.Identity) {
			row.Reachability.Detail = "no supported Linux route/expected hostname/enrolled identity configured"
			return row
		}
		authority, err := sshauthority.Package()
		if err != nil {
			row.Reachability.Detail = "package SSH authority unavailable"
			return row
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// OpenSSH's own lookup supports hashed hosts, patterns and markers. It
		// only reads the already enrolled station file; it never scans/enrolls keys.
		keygen := filepath.Join(filepath.Dir(authority.Executable()), "ssh-keygen")
		trusted, err := hasStationTrust(ctx, keygen, stationKnownHosts, s.Host)
		if err != nil || !trusted {
			row.Reachability.Detail = "enrolled station known-host binding unavailable"
			return row
		}
		args := stationSSHArguments(s, stationKnownHosts)
		output, result := execx.CaptureManaged(ctx, execx.ManagedPolicy{TerminationGrace: time.Second}, 64<<10, authority.Executable(), args...)
		if result.Code != 0 || result.Err != nil {
			row.Reachability.State = "unreachable"
			row.Reachability.Detail = "SSH did not return a verified sample (route, trust, authentication or timeout failure)"
			return row
		}
		return ParseLinux(s, output, time.Now(), staleAfter)
	}
}

func hasStationTrust(ctx context.Context, keygen, path, host string) (bool, error) {
	if !validTrustPath(path) || !filepath.IsAbs(keygen) || net.ParseIP(host) == nil {
		return false, fmt.Errorf("invalid station trust lookup")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false, fmt.Errorf("station known-host file unavailable")
	}
	output, result := execx.CaptureManaged(ctx, execx.ManagedPolicy{TerminationGrace: time.Second}, 32<<10, keygen, "-F", host, "-f", path)
	if result.Code == 1 && ctx.Err() == nil {
		return false, nil
	}
	if result.Code != 0 || result.Err != nil {
		return false, fmt.Errorf("station trust lookup failed")
	}
	return strings.TrimSpace(output) != "", nil
}

func stationSSHArguments(s Station, stationKnownHosts string) []string {
	return []string{"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "GlobalKnownHostsFile=/dev/null", "-o", "UserKnownHostsFile=" + quoteSSHValue(stationKnownHosts),
		"-o", "UpdateHostKeys=no", "-o", "VerifyHostKeyDNS=no", "-o", "ClearAllForwardings=yes",
		"-o", "ConnectTimeout=3", "-o", "ConnectionAttempts=1", "-o", "ServerAliveInterval=2", "-o", "ServerAliveCountMax=1",
		"-i", s.Identity, "-l", s.User, "--", s.Host, linuxRead}
}

func validTrustPath(path string) bool {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "%$") {
		return false
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// -o values are parsed again as OpenSSH configuration, even with exec argv.
// Quote spaces and escape config metacharacters; expansion tokens are rejected
// by validTrustPath so the preflight and SSH always read the same literal file.
func quoteSSHValue(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

func ParseLinux(s Station, output string, now time.Time, staleAfter time.Duration) Row {
	row := emptyRow(s.Name)
	sections := map[string][]string{}
	section := ""
	scan := bufio.NewScanner(strings.NewReader(output))
	for scan.Scan() {
		line := scan.Text()
		switch line {
		case "HOST", "TIME", "MEM", "PSI", "DISK":
			section = line
		default:
			sections[section] = append(sections[section], line)
		}
	}
	invalid := func() Row { row.Reachability.Detail = "invalid or mismatched Linux sample"; return row }
	if scan.Err() != nil || len(sections["HOST"]) != 1 || !strings.EqualFold(sections["HOST"][0], s.Hostname) || len(sections["TIME"]) != 1 {
		return invalid()
	}
	seconds, err := strconv.ParseInt(sections["TIME"][0], 10, 64)
	if err != nil {
		return invalid()
	}
	sampled := time.Unix(seconds, 0).UTC()
	if sampled.After(now.Add(5*time.Second)) || seconds <= 0 {
		return invalid()
	}
	state := "current"
	if now.Sub(sampled) > staleAfter {
		state = "stale"
	}
	row.Reachability = Reading{State: state, Source: row.Reachability.Source, SampledAt: &sampled, Value: "reachable"}
	values := map[string]uint64{}
	for _, line := range sections["MEM"] {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		value, e := strconv.ParseUint(fields[1], 10, 64)
		if e != nil || value > (^uint64(0))/1024 {
			continue
		}
		values[strings.TrimSuffix(fields[0], ":")] = value * 1024
	}
	total, tok := values["MemTotal"]
	available, aok := values["MemAvailable"]
	swap, sok := values["SwapTotal"]
	free, fok := values["SwapFree"]
	if tok && aok && sok && fok && total > 0 && available <= total && free <= swap {
		memory := Memory{TotalBytes: total, AvailableBytes: available, SwapTotalBytes: swap, SwapFreeBytes: free}
		for _, line := range sections["PSI"] {
			fields := strings.Fields(line)
			if len(fields) > 1 && fields[0] == "some" {
				for _, field := range fields[1:] {
					if strings.HasPrefix(field, "avg10=") {
						v, e := strconv.ParseFloat(strings.TrimPrefix(field, "avg10="), 64)
						if e == nil && v >= 0 && v <= 100 {
							memory.PressureSomeAvg10 = &v
						}
					}
				}
			}
		}
		row.Memory = Reading{State: state, Source: row.Memory.Source, SampledAt: &sampled, Value: memory}
	} else {
		row.Memory.Detail = "Linux memory counters missing or invalid"
	}
	if lines := sections["DISK"]; len(lines) == 2 {
		f := strings.Fields(lines[1])
		if len(f) == 6 && f[5] == "/" {
			total, e1 := strconv.ParseUint(f[1], 10, 64)
			free, e2 := strconv.ParseUint(f[3], 10, 64)
			if e1 == nil && e2 == nil && total > 0 && free <= total && total <= (^uint64(0))/1024 {
				row.Disk = Reading{State: state, Source: row.Disk.Source, SampledAt: &sampled, Value: Disk{Mount: "/", TotalBytes: total * 1024, AvailableBytes: free * 1024}}
			}
		}
	}
	if row.Disk.State == "unknown" {
		row.Disk.Detail = "root filesystem counters missing or invalid"
	}
	return row
}

func (r Reading) String() string {
	if r.SampledAt != nil {
		return fmt.Sprintf("%s@%s", r.State, r.SampledAt.Format(time.RFC3339))
	}
	return r.State
}
