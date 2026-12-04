# Scheduler fleet diagnostics

The optional [public resource-profile contract](fleet-resource-profiles.md)
adds retained Scheduler phase decisions with independently aged activity and
source/entry observations through the existing locked publisher. It does not
infer resource classes from process names, Incus limits or Git HEAD.

After normal Devkit packaging, run `kit/scripts/devkit fleet-diagnostics`.
No station arguments or per-station polling are needed. In a terminal it refreshes
automatically; Ctrl-C cancels and settles collection. Redirected output is a finite
JSONL stream of full fleet frames, beginning immediately with unknown readings and
updating as stations respond. Use `--watch` for continuous JSONL, or `--once` for a
single collection in a terminal. A slow station does not hold back other results.

Configure the existing inventory once in
`$XDG_CONFIG_HOME/devkit/fleet-diagnostics.json` (normally
`~/.config/devkit/fleet-diagnostics.json`):

```json
{
  "inventoryPath": "/absolute/path/to/maintained/fleet-inventory.json",
  "stationKnownHostsPath": "/absolute/path/to/already-enrolled/station-known-hosts",
  "refreshSeconds": 15,
  "timeoutSeconds": 5,
  "staleSeconds": 60
}
```

The inventory is Management's existing version1 `stations` and `controllers`
document. Historical `state`, route notes and last-seen annotations never become
live measurements. Every configured row remains visible, including unresolved
controllers. Supply the maintained local inventory path; the Windows resource
snapshot used during discovery is not a portable package default.

Linux collection uses each station's `worker_tail_ip`, `worker_user`,
`expected_hostname`, and `ssh_identity`. Missing routes are unknown. SSH uses the
package's existing executable and the configured enrolled station known-host file, batch authentication,
strict host-key verification and no forwarding. Inventory fingerprints do not
enroll keys. `stationKnownHostsPath` defaults to the user's existing
`~/.ssh/known_hosts`; it must already contain the station IP's enrolled record.
An optional explicit inventory `host_key_alias` selects an already enrolled alias
instead. Both the local lookup and SSH use that same alias; `worker_alias` is not
interpreted as host trust. Endpoint changes still belong to the inventory owner
and require normal identity verification. The view reports the selected alias
alongside the configured endpoint.
The package's GitHub Git known-host file is not station trust. OpenSSH's bounded
read-only `ssh-keygen -F` lookup checks the configured file before attempting a
connection, including hashed entries. Missing station trust reports unknown and
never triggers enrollment or a network key scan. An unpackaged source build
without the packaged SSH executable reports unknown;
it does not fall back to ambient SSH or acquire credentials. No mode change,
readiness/preparation, WSL wake, restart or repair runs during observation.
Paths with spaces are quoted for OpenSSH's configuration parser. Control characters
and OpenSSH expansion tokens (`%` and `$`) are rejected so preflight and connection
use the same literal file.

Successful hostname-bound reads expose `/proc/meminfo` counters in bytes,
`/proc/pressure/memory` some/avg10 when available, and root filesystem capacity
from `df -Pk /`. These are Linux/guest readings, not physical Windows host headroom
or a complete placement allowance. No Windows CIM or Incus collector is bound yet;
the view must not imply that Linux-only figures cover those layers. Swap remains
separate from available RAM. Memory/disk counters do not decide availability.

The view separates `hostObservation`, `wslObservation`, and `configuredSsh`.
Host and WSL observations remain unknown unless supplied by maintained independent
adapters. The optional four-station Windows adapter uses the existing fleet-mode
configuration and fixed `agent status` producer. Configure an absolute
`fleetModeConfigPath` and an explicit `fleetModeStations` mapping, for example:

```json
{
  "fleetModeConfigPath": "/absolute/path/to/fleet-mode/stations.json",
  "fleetModeStations": {
    "derpinator": "Derp",
    "drtalos": "Talos",
    "davidlich": "Lich",
    "spacequeen": "Queen"
  }
}
```

Add these optional keys to the diagnostics configuration after installing the
supporting binary. The existing producer config supplies its independently
enrolled Windows endpoints, expected hostnames, identities and known-host file.
No station-name heuristic or inventory fingerprint creates a trust binding.
Only explicitly mapped rows receive Windows status reads; unmapped rows remain
unknown. A verified hostname-bound response proves `hostObservation=responding`.
A successful `wslOff=true` observation proves `wslObservation=off`; false proves
`present` (an HCS WSL system or vmmemWSL exists), without proving distro readiness
or compute availability. A domain error leaves WSL unknown, even when the valid
response confirms the host. Stored mode intent is never used as observed state.
The adapter never invokes `vr`, restoration, preparation or a mode change.

Even a verified Linux sample
does not manufacture a physical-host or WSL-mode observation. For example, a host
can be confirmed responding with WSL present while the configured Linux SSH route
times out. That is a failed configured probe, not evidence that the host or WSL
is off. Historical inventory notes and forwarded discoveries never become live
host/WSL values.

`configuredSsh` identifies the configured endpoint, observation time `observedAt`,
and finite `outcome`. A verified sample is `current` or `stale` with outcome
`verified_sample`; route/access failures are `failed` with `no_route`, `timeout`,
`connection_refused`, `host_key_failed`, `authentication_failed`, or conservative
`probe_failed`. Missing configuration, tools or enrolled trust remain `unknown`
with `not_configured`, `tool_unavailable`, or `trust_unavailable`. Malformed or
foreign samples fail as `invalid_sample`; bounded-output and managed cleanup
failures have their own categories. Diagnostic categories describe only this
probe. Raw SSH stderr is bounded, classified in the C locale and never displayed.
An observed alternate endpoint is not adopted without normal inventory and
identity verification. No restart, wake, trust enrollment or route repair follows
from an observation.

For existing JSON consumers, `reachability` is retained with its original shape
and `current`/`stale`/`unknown`/`unreachable` states. It is a legacy alias for the
configured Linux SSH observation, never physical host reachability. New consumers
should use `configuredSsh`; the terminal explicitly labels host, WSL and configured
SSH separately. No consumer should infer availability or task completion from it.

Each reading retains its source `sampledAt` where available, distinct from probe
`observedAt` and frame `refreshedAt`. Old samples are stale; future timestamps,
foreign hostnames and malformed counters cannot become verified readings.
Missing pressure is a null/omitted pressure
field, not zero. Missing memory does not hide a valid disk reading.

Beads assignments, live agent turn activity and business placement availability
are independent fields. The current supplied interfaces have no universal station
assignment feed, generic local Go bridge to Codex App status, or cross-provider live
turn endpoint. These fields explicitly report unknown with their unsupported-source
reason. Per-ticket Beads state, old owner files, Incus labels, process survival and
pool eligibility are not substitutes. No private sessions, SQLite, auth files or
control tokens are read or displayed. This first collector does not claim complete
business-assignment/activity coverage; those adapters require their actual public
producer contracts.

An optional absolute `publicationPath` now accepts Scheduler's explicit
[versioned observation publication](fleet-observations-v1.md) for verified ticket
placements, generation-matched App/native observations and scoped fit. It is a
local regular JSON file, read once per refresh, bounded to 2 MiB. Missing/invalid optional data leaves those
fields unknown while Linux/Windows sampling continues. Export time never renews
source times; partial or empty coverage never proves idle or available. Use actual
Scheduler/Environment receiving and supported observations, not example fixtures,
for live coverage.

An optional absolute `currentWorkerBindingsPath`, alongside `publicationPath`,
enables automatic current-worker metadata reads during each normal refresh.
Environment supplies the trusted `environment/fleet-current-worker-bindings/v1`
document. Its pinned receiving contexts are separate from publication data; the
publication cannot choose a command or retarget a worker. At most eight bindings
are accepted, with four reads running concurrently. Each invokes only the fixed
guest metadata program through the existing supplied context. It verifies the
root-owned regular nonsymlink guest manifest, UUID, generation and exact cwd,
and returns only those nonsecret identity fields and the guest observation time.
No worker is started, restarted, assigned or enrolled by this operation.

Healthy worker results update the view independently of slow routes. Each read
has bounded output, a deadline and managed process-group cleanup. A failed read
invalidates only its pinned incarnation's older observation; it cannot erase a
newer concurrent observation. Worker-only updates preserve all decision, terminal,
actor and fit source times. They use the same locked atomic publication protocol
as `devkit fleet-observations publish ABSOLUTE_JSON_INPUT`, which Scheduler uses
for explicit owning decision/withdrawal updates after adoption. Do not replace
the shared file outside that protocol while automatic refresh is active.
These optional local state writes support diagnostics, never dispatch admission.
Missing bindings or unsupported actor readers remain unknown; this adds no App
bridge, daemon or universal activity feed.

When the owning carrier supplies the versioned native association and Environment
pins a compatible installed `nativeActivityExecutable` in its trusted worker
binding, the same refresh can report actual native turn status. It joins the exact
placement, current worker, workspace/root and public association before invoking
the fixed read-only reader. The association alone stays unknown. Missing or
unsupported actors stay unknown; no actor, upgrade or deployment is triggered by
the view. See the [native association contract](fleet-observations-v1.md#optional-owning-native-association-and-guarded-reader)
for the independent carrier lifecycle and receiving requirements.

A retained Scheduler placement does not expire merely because its decision is
old. It stays bound until exact withdrawal/supersession or an actual conflicting
incarnation. Its original decision `sampledAt` remains visible; assignment
`verifiedAt` is the fresh matching worker time used for staleness. Actor and fit
observations keep their own short freshness. Losing current-worker verification
cannot imply that the allocation ended or became available.

Collection runs at most eight station readers at a time. A mapped reader runs
its Windows and Linux probes concurrently, at most sixteen bounded SSH processes
overall; it joins both before settlement. Each SSH read has a
deadline, bounded output and managed process-group cleanup. Refresh cycles do not
overlap. Nonterminal callers should consume each full frame rather than concatenate
rows from different frames. `complete` means the collection cycle settled, including
explicit unavailable readings; it does not mean every reading succeeded.

## Finite selected health reports

`devkit fleet-diagnostics --snapshot` emits one final JSON snapshot after the
bounded collection settles. `--table` emits one compact table. Add repeatable
`--station NAME` arguments to select exact inventory names; omission keeps the
full roster. Unknown names or conflicting output modes fail before collection.
The existing redirected `--once`/`--watch` JSONL stream remains available.

For configured fleet-mode Windows lanes, each refresh reads Windows status before
any Linux, guest metadata or native status read for that station. Recorded intent,
restart inhibition and observed WSL presence are separate readings. Recorded VR,
observed WSL off, observed restart inhibition, unconfirmed Windows status or an
unreadable configured controller intent file suppress Linux and guest collection.
A responding WSL system does not clear recorded VR intent. No mode restoration,
wake, repair or scheduling is performed. Other stations and the initial
publication still progress independently.

Installed `probeExclusions` maps exact inventory names to owner-supplied reasons.
Excluded rows remain visible with `collectionPolicy=suppressed`; no Windows,
Linux, worker or native route is invoked for those rows. This supports the current
Darksteel replacement owner's exclusion without treating it as machine failure.
`--station` selection also limits automatic worker/native reads, while the entire
inventory still validates installed bindings.

Linux RAM, swap and filesystem values identify their sampled Linux scope. They
are not Windows backing-volume, pagefile or worker-cgroup measurements. Generic
Source/process facts remain explicitly unknown without a maintained typed source;
qualified native activity retains its exact provider/thread/turn scope. The
Windows-resource and host-cgroup portions of the health extension require their
own qualified provider bindings and installed receiving before full acceptance.
A guest probe starts its own timeout only after the Windows policy check settles.
Suppression is a local skip, not failed worker/native evidence: it does not write
shared invalidation records. Guest-derived native observations are filtered before
combining activity sources; independently bound App observations keep their own
source timestamps and freshness. Linux/guest reads require positively confirmed
false restart inhibition and noncontradictory mode evidence. An intent-file
helper cleanup failure makes the final report incomplete and stops the command,
including watch mode, with a nonzero exit.
## Optional Windows resource facts

The maintained Windows agent adds a fixed read-only `agent resources` verb.
Diagnostics calls it independently of `agent status`; a missing old-agent verb,
denied CIM class or optional query timeout leaves resource facts unknown and
preserves verified mode/inhibition/WSL facts. It never becomes a prerequisite for
an otherwise admitted Linux/guest read. Owner exclusions also skip this verb.

Physical available, current commit limit and committed bytes come from one
`GetPerformanceInfo` sample; page counts are checked before conversion by its
page size. Headroom is only the valid same-sample limit minus committed bytes.
The automatic-managed policy, configured pagefile initial/max settings and
runtime allocated/current/peak usage are separate facts. CIM sizes retain their
reported MB units. Completed query records can survive a later optional query
timeout. The reader reports current volume free, quota-adjusted caller available
and caller total distinctly. Policy, configured maxima and volume free supply no
claim of future pagefile growth or future commit capacity.

An absent `vhdBacking` agent input yields an unknown VHD volume. A supplied input
must contain its owner-qualified local `path`, `expectedAccountSid` and `sourceRef`;
only the matching current account and an existing unchanged VHD file permit that
configured-volume observation. No target WSL startup or registry discovery occurs
in status/resources. Per-station enrollment and ordinary Windows receiving must
qualify the input; another station's historical path is never a fleet default.
Actual paging volumes are bound to the runtime pagefile names. Resource reads use
only fixed native APIs and a bounded fixed local CIM script, never a command or
credential selected by publication data. Native Windows qualification and normal
pinned agent adoption remain required before new live resource coverage is claimed.

Synchronous memory/volume APIs run only in a fixed same-image child with a
two-second operation deadline; the resource observation has an eight-second
budget. The fixed CIM child has a three-second deadline. Process exit and pipe
EOF are checked independently, including after cancellation or an error exit;
unconfirmed settlement is fatal to the collection, while a settled optional
timeout remains resource-scoped unknown. No mode or WSL lifecycle runs in either
child. The Windows SSH observation allows twelve seconds for bounded settlement.

Before opening a configured VHD backing file, the helper requires a fixed local drive and a
local Volume GUID. It retains a metadata-only, non-reparse file handle, requires
that handle's GUID to match, and selects the volume counter using that held
handle's GUID. File identity and GUID are rechecked after the sample, including a new metadata open of the configured name while the original handle remains held. Mapped
network drives and unverified VHD inputs remain unknown.
Each emitted frame ages every resource fact from its own original source time;
a slow unrelated station cannot keep old capacity marked current.

An unavailable backing volume can include a `diagnostic` with the first failed
stage, fixed native API name, numeric native error/result, and the helper's
launch, timeout, exit and independent cleanup outcomes. These are observations,
not a privilege diagnosis or permission to retry. No stderr or exception text is
published. A failed volume stays unknown without erasing independent memory or
pagefile facts. Retained-file, local-volume and pathname-reopen checks remain
mandatory for the retained-file scope; a diagnostic does not establish capacity.
Adopt the compatible reader before an agent emits the optional diagnostic.

Pagefiles use a separate `identityScope: "cim_path_os_volume"` observation.
The fixed `Win32_PageFileUsage.Name` path and its original `bindingObservedAt`
identify the runtime CIM evidence. The helper resolves that absolute path to a
fixed local volume GUID, opens only the GUID root directory for metadata, and
checks its GUID and root-object identity before and after the space counters.
It rechecks the original path's volume mapping and reopens the GUID root while
retaining the first handle. A missing, remote, remapped or replaced volume is
unknown. The active pagefile itself is never opened, retried or assigned a file
identity by this scope. `retained_file` continues to identify the VHD path/SID
checks. The consumer ages the CIM path binding independently of newer counters;
neither a volume association nor available disk space establishes future commit
growth. Adopt the compatible reader before emitting these additive scope fields.

The reader joins the new scope to exactly one matching qualified local path in
the same response's sanitized runtime `pagefileUsage`, with the same original
observation time and fixed source. That binding cannot postdate the volume
counters. Missing or conflicting usage invalidates only that volume. Optional
scope/time members are decoded before duplicate keys can collapse: repeated
identical or case-equivalent members, wrong JSON types and malformed times
quarantine the affected volume rather than reverting to legacy file scope.
Repeated or case-equivalent runtime `pagefileUsage` objects and repeated usage
fact members are also ambiguous. Their fields are never merged to construct an
association: usage and dependent OS-volume counters become unknown while
independent memory and retained-file observations remain available.
This also applies to repeated or case-equivalent row names and usage counters
inside the raw usage array. Removing the isolated usage field preserves the
original order and spelling of unrelated resource members.

The separate native mapping contracts are
[GetVolumePathNameW](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-getvolumepathnamew)
and [GetVolumeNameForVolumeMountPointW](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-getvolumenameforvolumemountpointw).

The API definitions are [PERFORMANCE_INFORMATION](https://learn.microsoft.com/en-us/windows/win32/api/psapi/ns-psapi-performance_information),
[pagefile runtime usage](https://learn.microsoft.com/en-us/windows/win32/cimwin32prov/win32-pagefileusage),
[configured pagefile settings](https://learn.microsoft.com/en-us/windows/win32/cimwin32prov/win32-pagefilesetting),
and [volume space counters](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-getdiskfreespaceexw).

Optional host-side payload cgroup counters use a separately qualified fixed HOST
receiver. See [fixed host payload memory](fleet-payload-memory.md) for the wire,
policy and cleanup contract; absent serving routes remain unknown.
