# bsp-8jo: zero-argument Scheduler fleet diagnostics

## Commission and current boundary

Ticket bsp-8jo requests one on-demand view across the configured fleet, automatic
refresh, reachability and availability, disk and memory pressure, current Beads
assignments where available, and independent live agent turn activity. Show source
sample times and stale, unreachable and unknown readings explicitly. A slow/offline
station must not prevent current readings for other stations from being returned.

Assigned source: this dedicated Devkit checkout, accepted master
9a757a7b7e839cb2c22ce77a6e32da0a6825ed23 at supply. Management owns business
acceptance. Scheduler owns placement; bsp-dnu and bsp-kvk retain priority.
Initial phase permits existing App/file/source/search/edit/Git work only. No Go
compilation/tests, Nix evaluation/build, Java/SBT, remote/backend/DB, full CI or
new worker has been issued. This plan is preparation, not an accepted design or
implementation claim.

## Discovery

- Canonical entry is kit/scripts/devkit, a thin exec shim to kit/bin/devctl.
- cli/devctl is the maintained Go module. main.go dispatches registered commands
  after shared CLI/config setup. Inspect that setup before adding a zero-argument
  command so unrelated overlay prerequisites do not prevent the fleet view.
- internal/fleetmode is a separate VR-mode controller, with an exactly-four-station
  Windows configuration and mode observations. It does not supply the requested
  telemetry, Beads or active-turn contracts. Do not infer availability from its
  mode state or replace the configured fleet with its four-station restriction.
- No maintained consolidation interface for the requested data was identified in
  the assigned source. Management has been asked for its existing public producers,
  current locators/contracts, default inventory, accepted decisions and intended
  refresh surface. Do not invent endpoint paths or infer activity from assignments.
- AGENTS.md and kit/docs/execution-posture.md apply. Preserve enrolled trust,
  credential confidentiality, containment, protected history/data and one writer.
  The view must observe existing sources, without creating admission machinery.

## Proposed implementation sequence (pending source contracts)

1. Bind the maintained configured inventory and independent observation producers.
   Confirm producer timestamps, missing/error representation, timeout/cancellation,
   source ownership and any existing cache/watch semantics.
2. Implement the aggregate representation and bounded per-source reads. Keep source
   observation time distinct from view refresh time; retain explicit missing values.
   Reachability, placement availability, pressure, assignments and live turns must
   retain independent meanings. Do not treat an unavailable activity source as idle.
3. Add the ordinary CLI surface and automatic refresh using the agreed maintained
   interface. Return partial current results without a global wait on a slow host;
   cancel/settle work on exit and prevent overlapping unbounded refresh requests.
4. Add consequence tests at actual adapter/aggregation seams; document invocation,
   source times, staleness policy and partial-failure output.
5. Obtain normal independent complete-candidate review, then full required Devkit
   validation and ordinary publication. Management judges the bounded result;
   source publication alone does not establish installed receiving.

## Acceptance cases to make concrete with the producers

- Zero arguments discover the configured fleet and return every configured station.
- A current station remains visible while another station is offline or slow.
- A stale sample retains its actual observation time and is labelled stale.
- Missing sample, invalid data, producer failure and unreachable transport remain
  distinguishable; a view refresh never makes an old source sample current.
- Beads assigned/live-turn inactive, Beads absent/live-turn active, and unavailable
  producer cases show independent observations without false idle/availability.
- Automatic refresh updates the view, retains bounded work, and exits cleanly.
- Source errors do not erase unaffected observations or expose credentials.

## Validation commands and real process graph (unissued)

Let R be the absolute root of this checkout, as recorded in sibling
DEVKIT-RECEIVING.txt. Scheduler must place the actual tools phase before execution.
Focused package selectors will be finalized after the source adapters are known.
They are not yet an executable validation request.

Canonical build:

    /run/current-system/sw/bin/dev-all-runtime-tools make -C "$R/cli/devctl" build

Graph: existing App -> wsl.exe -> supplied dev-all-runtime-tools -> make -> shell,
mkdir and CGO_ENABLED=0 go build -> Go compiler/assembler/linker children. Output is
R/kit/bin/devctl. No native worker, Source model, Java/SBT or target deployment.

Normal full module suite:

    /run/current-system/sw/bin/dev-all-runtime-tools make -C "$R/cli/devctl" test

Graph: supplied tools -> make -> shell -> two sequential Nix build calls for
native-reset-test-config and devctl-test-tools, Nix daemon/builders/dependency
realization as required -> supplied ssh -V -> go test -count=1 ./... -> Go toolchain
and package test executables with their maintained integration subprocesses.
This route is not Go-only. Its fixture/dependency closure must be priced as such.

Normal repository CI:

    /run/current-system/sw/bin/dev-all-runtime-tools make -C "$R" ci-cheap

Graph: tools -> make -> Python dependency supplier tests -> Nix build
.#devctl-ci-dependencies -> Python immutable dependency wrapper -> make ci-cheap-run
-> build-cli and full module suite above -> native-reset-custody-gate (Nix current
system evaluation and custody VM fixture build/readback) -> Nix flake check ->
devctl-overlay-runtime-authority (Nix tools build, Python tests and maintained
Nix authority script) -> Nix develop overlay metadata validator -> shell overlay
lock check -> supported CLI runtime-matrix dry run -> maintained retired-runtime
and Nix overlay guards. Nix daemon/builders and VM/integration children may execute;
this is a broader tools frame, not a Go-only or Product/SBT frame.

.github/workflows/devctl-ci.yml additionally declares the separate
postgres-broker-container job running make postgres-broker-container-smoke. Its
container/runtime dependencies and actual publication requirements must be included
when arranging complete ordinary validation; it has not run or been reserved.

## Progress and outstanding joins

Intake and source discovery performed. Ticket read exit0 with configured Nix system
PATH; literal WSL command first failed because dirname was absent from default
PATH. Environment received the actual result and successful ordinary correction.
Management received bounded source-contract questions directly. Scheduler received
successful initial receiving. No implementation, tests, review, publication or
installed receiving is claimed. Next: consume Management's source/interface input,
then implement in this sole assigned checkout and return actual tools demand.

Additional intake finding: Management's current thread result says it has no
verified source locators, names Scheduler as consumer and Environment as the data
source contact, and leaves refresh as an implementation choice. Requests for
recognized maintained source roots/public producer contracts have therefore gone
to Environment and Scheduler. This is a source-contract join, not missing business
consent or a reason to construct a new telemetry service. Existing
internal/execx/run.go supplies bounded managed subprocess capture/cancellation;
reuse its supported behavior if actual producer adapters require subprocesses.

Scheduler's bounded consumer report supplies these observed interfaces (not a
complete maintained API or a source-ownership warranty):

- Inventory snapshot: C:/Users/Shadow's Throne/.codex/resources/management/
  5e03b2be75791f78e97347648fc27e37f3549fa9/docs/workflows/fleet-inventory.json.
  It was read successfully. Version1 has controllers plus stations; station route
  notes and state markers have historical dates and are not current telemetry.
  No source row or key fingerprint in this snapshot enrolls host trust.
- Public agent state: codex_app.read_thread with hostId/threadId/includeTurns:false.
  Metadata includes id/title/status/cwd/updatedAt. This is an App tool interface,
  not a directly callable Go protocol established by this task. Agent-host mappings
  and activity precision still need the supplying contract.
- Commitments: owner lifetime messages and task-local Scheduler placement files.
  These are not a complete fleet assignment API. A process or open lease does not
  prove a releasable business commitment.
- Beads: bd.sh show ID --json. Aggregate assignment schema remains unestablished.
- Telemetry: paired Windows Win32_OperatingSystem/vmmemWSL observations and Linux
  /proc/meminfo, /proc/swaps, /proc/pressure/memory; public allocation receipts.
  No consolidated producer currently supplied. Existing collectors/source ownership,
  route support, disk readings and cross-host activity mapping remain to discover.

Do not ship the observed Windows snapshot path as a portable default, read private
rollouts, hardcode task placement files, or claim historical inventory state is live
reachability. Environment has the concrete maintained-interface discovery request.

## Candidate implementation (2026-12-02)

Environment's sibling PUBLIC-DATA-SOURCE-MAP.txt and current receiving consumed.
Actual code now exists in cli/devctl/internal/fleetdiag, with early dispatch from
main.go and kit/docs/fleet-diagnostics.md. It reads the maintained inventory v1,
streams incremental full fleet frames, limits collection to eight simultaneous
readers, settles managed SSH process groups before the next cycle, and reads
Linux meminfo/PSI/root disk counters without host mutations. Terminal invocation
refreshes automatically; redirected output is finite JSONL unless --watch is used.
Configuration uses the ordinary XDG devkit directory and points to the maintained
inventory; no historical Windows resource path is embedded as a portable default.
Independent availability/Beads/live-turn fields state unknown with exact absent
contract reasons. Windows physical-host and Incus guest/cap allowance adapters are
not claimed. Environment confirms no universal fresh assignment feed, generic Go
App-tool bridge or unified cross-provider turn endpoint is supplied.

Tests are written for partial offline/current results, source-time freshness,
foreign/future samples, independent invalid counters, configured zero-argument
CLI, bounded config and watch cancellation. No test/compiler/build has run yet.
Scheduler has the exact next focused request:

    wsl.exe -d NixOS --exec /run/current-system/sw/bin/dev-all-runtime-tools env GOMAXPROCS=2 CGO_ENABLED=0 go -C /home/bayesartre/dev/commissions/environment-maintenance-window-20261125/darksteel-runtime-successor-prepared-20261127/bsp-8jo-spare-assessment-20261201/devkit-accepted-source/cli/devctl test -p 1 -count=1 -timeout=60s ./internal/fleetdiag

Graph: existing App -> WSL -> supplied tool wrapper (exports paths; no implicit
worker/build) -> env -> Go tool driver -> serialized package compile/vet/link
children (-p1, GOMAXPROCS2) -> injected-fixture test executable. No real remote
SSH, Java/SBT, DB/browser, Nix evaluation/build or new Source/native worker.
Formatting with supplied gofmt is requested in the same ordinary tools placement.
Normal broader Nix/Make/CI validation, independent review, source publication and
actual configured receiving remain open; candidate code is not ticket completion.

Focused receiving: supplied gofmt on fleetdiag files and main.go exited0.
Scheduler-selected exact focused Go test exited0:
`ok devkit/cli/devctl/internal/fleetdiag 0.007s`.
No real SSH/provider/DB/Nix branch executed. Scheduler now has the separately
requested canonical make build graph with GOMAXPROCS2/CGO0/GOFLAGS=-p=1.
Management has the focused result and request for its ordinary independent review
route. Review/full CI/publication/configured receiving and the explicitly missing
producer adapters remain open. This is actual tested candidate readiness, not a
complete fleet/task acceptance claim.

Integration receiving: selected canonical make build with GOMAXPROCS2/CGO0/
GOFLAGS=-p=1 exited0. The supported kit/scripts/devkit zero-argument smoke also
exited0 using a temporary XDG config and an unresolved controller fixture; it
returned two full fleet frames with explicit unknowns and no remote probe.
Exact smoke source is sibling CLI-SMOKE.py. Actual focused test target was only
./internal/fleetdiag; no root-package assertions were claimed. All selected Go
and smoke execution has ended. Independent review route was requested directly
from Management; broader normal graph returned to Scheduler without issuing it.

Independent review P1 and correction: initial whole-candidate review found that
sshauthority.Package().KnownHostsFile is bound to GitHub-only Git keys, not fleet
station keys. Corrected collector configuration now accepts an existing enrolled
stationKnownHostsPath (default existing ~/.ssh/known_hosts), separately from Git
trust. Immutable packaged OpenSSH remains selected. Its sibling ssh-keygen -F
performs a bounded read-only lookup of the station IP in the configured file;
missing/no matching trust reports unknown before network entry. No key scan,
fingerprint enrollment, trust rewrite or relaxed host checking was added.

Regression executes local OpenSSH lookup against the public GitHub-only fixture
(which must not match a station IP) and a separate test-only enrolled station
record (which must match), validates strict/no-update SSH arguments and checks
source trust bytes unchanged. Repeated focused suite after the real correction
exited0 (fleetdiag 0.069s); bounded gofmt also0. This test graph adds only local
public-fixture ssh-keygen reads, no remote SSH. The earlier integration build and
wrapper smoke apply to the pre-correction candidate; a current build/full CI is
still required. Minimal four-file implementation/test/doc delta is returned for
independent re-review, along with this truthful plan correction.

Independent delta review resolved P1 and found P2: UserKnownHostsFile's value
requires OpenSSH config quoting even when exec argv preserves spaces. Corrected
literal config quoting, rejecting control characters and expansion tokens (%/$)
so preflight and connection name the same file. The regression now uses a path
containing spaces and actual local immutable-tool ssh -G -F /dev/null parsing
(no network/authentication/private config), in addition to actual ssh-keygen
fixture lookups. Focused suite after P2 fix0 (0.029s), gofmt0. Canonical main
rebuild0 and supported wrapper/temp-XDG smoke0 now apply to this corrected
candidate. No Nix/full CI, real station probe or publication was performed.
