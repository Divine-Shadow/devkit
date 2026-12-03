package fleetdiag

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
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
	return func(ctx context.Context, s Station) (row Row) {
		row = emptyRow(s.Name)
		defer func() { row.ConfiguredSSH.HostKeyAlias = s.HostKeyAlias }()
		if net.ParseIP(s.Host) == nil || !safeName(s.User) || !safeName(s.Hostname) || !filepath.IsAbs(s.Identity) || (s.HostKeyAlias != "" && !validHostKeyAlias(s.HostKeyAlias)) {
			row.Reachability.Detail = "no supported Linux route/expected hostname/enrolled identity configured"
			return configuredSSHReading(row, s.Host, time.Now(), "not_configured", "unknown")
		}
		authority, err := sshauthority.Package()
		if err != nil {
			row.Reachability.Detail = "package SSH authority unavailable"
			return configuredSSHReading(row, s.Host, time.Now(), "tool_unavailable", "unknown")
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// OpenSSH's own lookup supports hashed hosts, patterns and markers. It
		// only reads the already enrolled station file; it never scans/enrolls keys.
		keygen := filepath.Join(filepath.Dir(authority.Executable()), "ssh-keygen")
		trustName := s.Host
		if s.HostKeyAlias != "" {
			trustName = s.HostKeyAlias
		}
		trusted, err := hasStationTrust(ctx, keygen, stationKnownHosts, trustName)
		if err != nil || !trusted {
			row.Reachability.Detail = "enrolled station known-host binding unavailable"
			return configuredSSHReading(row, s.Host, time.Now(), "trust_unavailable", "unknown")
		}
		args := stationSSHArguments(s, stationKnownHosts)
		output, outcome := runSSHProbe(ctx, authority.Executable(), args...)
		if outcome != "verified_exit" {
			row = failedSSHProbe(row, s.Host, time.Now(), outcome)
			row.ConfiguredSSH.HostKeyAlias = s.HostKeyAlias
			return row
		}
		return ParseLinux(s, output, time.Now(), staleAfter)
	}
}

func hasStationTrust(ctx context.Context, keygen, path, host string) (bool, error) {
	if !validTrustPath(path) || !filepath.IsAbs(keygen) || !validHostKeyAlias(host) {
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
	args := []string{"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "GlobalKnownHostsFile=/dev/null", "-o", "UserKnownHostsFile=" + quoteSSHValue(stationKnownHosts),
		"-o", "UpdateHostKeys=no", "-o", "VerifyHostKeyDNS=no", "-o", "ClearAllForwardings=yes",
		"-o", "ConnectTimeout=3", "-o", "ConnectionAttempts=1", "-o", "ServerAliveInterval=2", "-o", "ServerAliveCountMax=1"}
	if s.HostKeyAlias != "" {
		args = append(args, "-o", "HostKeyAlias="+s.HostKeyAlias)
	}
	return append(args, "-i", s.Identity, "-l", s.User, "--", s.Host, linuxRead)
}

func validHostKeyAlias(value string) bool {
	if net.ParseIP(value) != nil {
		return true
	}
	return safeName(value) && value[0] != '-' && value[0] != '.'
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
	invalid := func() Row {
		row.Reachability.Detail = "invalid or mismatched Linux sample"
		row = configuredSSHReading(row, s.Host, now, "invalid_sample", "failed")
		row.ConfiguredSSH.HostKeyAlias = s.HostKeyAlias
		return row
	}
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
	row = configuredSSHReading(row, s.Host, now, "verified_sample", state)
	row.ConfiguredSSH.HostKeyAlias = s.HostKeyAlias
	return row
}

// configuredSSHReading updates only the configured route observation. In
// particular, a failed route must not overwrite independently supplied host/WSL
// observations. reachability is retained as the legacy SSH-scoped JSON field.
func configuredSSHReading(row Row, endpoint string, observed time.Time, outcome, state string) Row {
	observed = observed.UTC()
	row.ConfiguredSSH = row.Reachability
	row.ConfiguredSSH.State = state
	row.ConfiguredSSH.Source = "configured Linux SSH probe"
	row.ConfiguredSSH.Endpoint = endpoint
	row.ConfiguredSSH.ObservedAt = &observed
	row.ConfiguredSSH.Outcome = outcome
	return row
}

func failedSSHProbe(row Row, endpoint string, observed time.Time, outcome string) Row {
	row.Reachability.State = "unreachable" // compatibility: configured SSH, never physical host power
	row.Reachability.Detail = "configured Linux SSH probe failed; host and WSL observations are independent"
	return configuredSSHReading(row, endpoint, observed, outcome, "failed")
}

// probeOutput bounds retained diagnostics and cancels the existing managed
// process group on overflow. Raw stderr is used only for finite classification
// and is never included in fleet output or interpreted as host/WSL authority.
type probeOutput struct {
	data     []byte
	limit    int
	overflow bool
	cancel   context.CancelFunc
}

func (w *probeOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := w.limit - len(w.data)
	if len(p) > remaining {
		w.data = append(w.data, p[:remaining]...)
		w.overflow = true
		w.cancel()
	} else {
		w.data = append(w.data, p...)
	}
	return n, nil
}

func runSSHProbe(parent context.Context, executable string, args ...string) (string, string) {
	output, _, outcome := runConfiguredProbe(parent, executable, args...)
	if outcome != "verified_exit" {
		return "", outcome
	}
	return output, outcome
}

// runConfiguredProbe also retains bounded stdout from normal nonzero exits so
// the maintained fleet-mode status protocol can validate its exit1 domain result.
func runConfiguredProbe(parent context.Context, executable string, args ...string) (string, int, string) {
	return runConfiguredCommand(parent, exec.Command(executable, args...))
}

func runConfiguredCommand(parent context.Context, cmd *exec.Cmd) (string, int, string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stdout := &probeOutput{limit: 64 << 10, cancel: cancel}
	stderr := &probeOutput{limit: 8 << 10, cancel: cancel}
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	result := execx.RunManagedCommand(ctx, execx.ManagedPolicy{TerminationGrace: time.Second}, cmd)
	if execx.IsManagedCleanupError(result.Err) {
		return "", -1, "cleanup_failed"
	}
	if stdout.overflow || stderr.overflow {
		return "", -1, "output_limit"
	}
	if parent.Err() == context.DeadlineExceeded {
		return "", -1, "timeout"
	}
	if parent.Err() != nil {
		return "", -1, "cancelled"
	}
	if result.Code == 0 && result.Err == nil {
		return string(stdout.data), 0, "verified_exit"
	}
	if result.Code != 255 {
		return string(stdout.data), result.Code, "probe_failed"
	}
	return "", 255, classifySSHFailure(string(stderr.data))
}

func classifySSHFailure(diagnostic string) string {
	diagnostic = strings.ToLower(diagnostic)
	switch {
	case strings.Contains(diagnostic, "no route to host"), strings.Contains(diagnostic, "network is unreachable"):
		return "no_route"
	case strings.Contains(diagnostic, "connection timed out"), strings.Contains(diagnostic, "operation timed out"):
		return "timeout"
	case strings.Contains(diagnostic, "connection refused"):
		return "connection_refused"
	case strings.Contains(diagnostic, "host key verification failed"), strings.Contains(diagnostic, "remote host identification has changed"):
		return "host_key_failed"
	case strings.Contains(diagnostic, "permission denied"), strings.Contains(diagnostic, "authentication failed"):
		return "authentication_failed"
	default:
		return "probe_failed"
	}
}

func (r Reading) String() string {
	if r.SampledAt != nil {
		return fmt.Sprintf("%s@%s", r.State, r.SampledAt.Format(time.RFC3339))
	}
	if r.ObservedAt != nil {
		return fmt.Sprintf("%s@%s", r.State, r.ObservedAt.Format(time.RFC3339))
	}
	return r.State
}
