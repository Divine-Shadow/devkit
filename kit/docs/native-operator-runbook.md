# Native Operator Runbook

Follow [execution posture](execution-posture.md): ordinary sandbox work has no
management identity-issuer prerequisite; containment and guarded access remain.

Devkit's supported runtime is Nix flakes plus the native sandbox. Use
`kit/scripts/devkit` as the operator entrypoint. It execs `kit/bin/devctl` and
fails loudly if the compiled binary is missing.

## Build

```bash
make -C cli/devctl build
```

The build writes `kit/bin/devctl`. Direct binary invocation is allowed for power
users, but scripts and runbooks should use `kit/scripts/devkit`.

## Launch

Start one or more agents for an overlay:

```bash
kit/scripts/devkit -p dev-all up --repo ouroboros-ide --count 2
kit/scripts/devkit -p dev-all status --repo ouroboros-ide --ready
```

For a single-overlay repo, use that overlay:

```bash
kit/scripts/devkit -p ouroboros-static-front-end up --repo ouroboros-static-front-end --count 1
```

## Exec And Attach

Run a non-interactive command inside an agent sandbox:

```bash
kit/scripts/devkit -p dev-all exec 1 --repo ouroboros-ide -- bash -lc 'pwd && codex --version'
```

For a noninteractive command, `exec` and `native exec` accept a positive duration,
for example `exec 1 --repo ouroboros-ide --timeout 5m -- COMMAND`. The default has
no command deadline. Cancellation or a selected deadline terminates and waits for
the command's process group, with bounded termination and output draining. A
deadline returns 124, cancellation 130, and cleanup failure 125; ordinary payload
exit codes remain unchanged. Descendants that create separate process groups
need their own owner to forward termination and reap them. These exit codes do
not certify cleanup of a separate redirected group or of an earlier invocation.
Interactive terminal input retains its existing foreground lifecycle and rejects
`--timeout`. Systemd-owned managed app-servers also reject this command deadline.

Open an interactive shell:

```bash
kit/scripts/devkit -p dev-all attach 1 --repo ouroboros-ide
```

The sandbox should expose:

- `DEVKIT_NATIVE_AGENT=1`
- for `dev-all`, `CODEX_HOME` under the repo-local per-agent `.devhome-agentN`
  directory so tmux and `codex resume` see the same session history
- `DOCKER_HOST=unix://...` only when brokered OCI access is configured
- no direct `/var/run/docker.sock` bind for standard agents

## Scale

Resize the agent set:

```bash
kit/scripts/devkit -p dev-all scale 3 --repo ouroboros-ide
kit/scripts/devkit -p dev-all status --repo ouroboros-ide --ready
```

`scale` updates native manifests and preserves per-agent state under the native
state root.

## Git Lane Custody And Migration

Every prepared native lane owns a separate bare common repository:

```text
<worktree-root>/.devkit/git/agentN/<repo>.git
```

The marker in that directory binds the repository, source-declared origin, and
`agentN` identity. Git refs, linked-worktree registrations, index files, and
transaction locks therefore remain inside one execution lane. Relative `.git`,
`commondir`, and reverse `gitdir` pointers keep the complete lane topology
portable when the worktree root is projected at another sandbox path.

Older installations may still have lanes linked to the legacy shared path
`<worktree-root>/.devkit/git/<repo>.git`. Migrate one idle lane through the
selected-slot reset boundary:

```bash
kit/scripts/devkit -p dev-all native reset --repo ouroboros-ide --index 1
```

That reset creates the selected lane's new common repository. It leaves the
legacy common repository, sibling worktrees, refs, locks, and processes
unchanged, so an active legacy agent2 can coexist with a reconstructed agent1.
Repeat only when each remaining lane reaches its own disposable boundary. A
whole-prefix reset may remove the legacy common repository because that command
first proves the complete source-declared slot set is idle.

A selected-slot reset accepts an exact shared manifest or a canonical larger
manifest whose current-capacity prefix exactly matches source-derived geometry.
It preserves the entire existing manifest, unrelated suffix homes, Git metadata,
processes and GUI history. It does not retire surplus slots merely because a
source count was reduced. The installed reset validates the selected persistent
home and references. A matching home and slot state permit retention in place
without a cold copy. Other applicable resets use package-owned cold capture.
Respect all installed checks and refusals. Never perform manual capture or
delay replacement for local history. A pending, malformed
or symlinked global manifest-shrink journal refuses; selected reset does not
recover an unrelated transaction. No broader writable history mount is needed.

Broad suffix retirement has distinct custody laws. The retained implementation
validates indices against the prior installed manifest, so any explicit broader
owner must retain the ability to preserve legacy `agentN` after the new source
count makes `N` out of range for an ordinary selected reset. There is no standalone
shrink-recovery command. Do not use selected reset as a global cleanup request.
For a legacy surplus the broad custody checks require the exact v1 ownership
marker and source identity, forward `.git` link, reverse worktree registration,
branch, and clean/no-ahead custody. The shared legacy common repository and
retained siblings remain protected. The following historical-layout rules
describe broad retirement custody, not selected reset admission.

The still-older historical layout may register a surplus linked worktree under
the ordinary source checkout at `<host-root>/<repo>/.git/worktrees/<entry>`.
Manifest shrink accepts that layout only when the common path is derived
exactly from the manifest's worktree root and repository, all paths and
forward/reverse links are canonical, the source and branch identities are
exact, and the branch commit is contained in a fresh current remote base.
Origin comparison is byte-exact except for the one historical
`dev-all`/`ouroboros-ide` migration: strict raw GitHub SSH forms may identify
the same owner/repository across the old SCP and declared port-443 spellings.
Likewise, only that historical domain may use the fully derived
`codex/agentN/main` ref instead of canonical `agentN`. Every existing allowed
ref is current-remote-contained even when it is not the branch selected by the
present worktree. The
present worktree's bounded, exact `.git` pointer is the sole selector for its
active historical registration; unrelated and stale entries in the shared
registration directory are not enumerated or treated as lane custody. When the
worktree is already absent, exact `agentN` and the one historical branch
spelling are resolved across the lane, legacy, and historical common
repositories instead. When more than one
branch domain survives, every discovered commit must be independently contained
in the same freshly fetched current base; equal or divergent contained copies
are safe migration residue, and the preserved historical domain is preferred
when present. A sole historical domain receives that same current-remote proof,
while sole lane/legacy domains retain their existing local-base check. A stale
historical registration and its metadata locks are
then protected but inert: this transaction neither reads through nor mutates
that metadata, and it still protects any surviving branch through the same
current-remote containment proof.

The protected source checkout's potentially stale `refs/remotes/origin/<base>` is
not ancestry or setup-tree authority for this historical layout. One
operation-bound proof fetches the base once for the full surplus suffix and
uses that exact fetched commit for both checks through package-owned Git/SSH
configuration and the managed egress proxy. The fetch is idle-bounded with
process-group cleanup and stores only missing remote objects in source-derived
disjoint scratch; a proof-local alternate reads the historical objects.
Ambient Git config, object redirection, HOME, and TMP settings are removed, and
the source checkout's objects, refs, indexes, metadata, and content remain
read-only.

Historical-root shrink refuses any Git lock, non-ignored untracked file,
gitlink/submodule, unexpected tracked difference, non-stage-zero entry,
assume-unchanged/skip-worktree bit, or sparse checkout. `dev-all` declares only
three generated setup-layer tracked exceptions: `.codex/config.toml`,
`scripts/devops/governance-control-plane`, and
`scripts/devops/governance-mcp-stdio-forward`. Separately, only ignored residue
below the real directory roots `.bsp`, `logs`, `project/project/target`,
`project/target`, and `target`
may leave with the staged worktree. Global config and `.git/info/exclude` do not
authorize any other ignored path. These declarations are exact paths, not
globs or operator overrides. Retirement still stages only the surplus
worktree, home, and state through the durable shrink journal. The historical
metadata and branch ref remain byte-identical until a later proven-idle
whole-prefix reset.

## Down

Stop broker state for the overlay and clean lifecycle metadata:

```bash
kit/scripts/devkit -p dev-all down --repo ouroboros-ide --count 3
```

Use the same broker socket and state-root overrides on `down` that were used on
`up` when running isolated smokes.

## Troubleshooting

Reconnect a lost client normally when the assigned supply is known healthy.
Correct ordinary implementation failures in place on healthy supply. Leave
unknown occupants untouched for Environment.

For failed or degraded disposable supply, including partial construction, have
Environment immediately withdraw the allocation and start replacement from
accepted source, even on the same package. Never wait for diagnosis, salvage
or the previous holder.

In parallel, the supplier diagnoses from permitted evidence and corrects
generic defects on healthy supply, even if replacement is blocked. Never
repair or reactivate the failed allocation, even to collect evidence.
Reproduce only with separate authorization on fresh isolated supply.

Protect durable records in Beads. Never attempt to preserve unpassed work,
including by copying or snapshotting a workspace. Maintain independent custody
of all effects through settlement, including partial and uncertain effects.
Never repeat an uncertain effect.

Broker:

```bash
kit/scripts/devkit -p dev-all broker status --format json
kit/scripts/devkit -p dev-all logs --repo ouroboros-ide --tail 50 --format json
```

The selected station owner also supplies `broker assess-recovery --format json`
for a bounded read of its existing recovery predicates. The request accepts no
caller-selected broker root, PID, unit, policy, witness, or transport. Its
`classification` is a snapshot, never stop/start permission; the lifecycle
command revalidates every binding before an effect. Operators must use an
admitted station route and coordinate every consumer of the shared endpoint.

If brokered OCI commands fail, confirm that `DOCKER_HOST` points at the
broker socket in `exec`, that the socket exists, and that the requested image is
allowed by overlay policy.

Egress:

```bash
kit/scripts/devkit -p dev-all exec 1 --repo ouroboros-ide -- bash -lc 'env | grep -E "HTTP_PROXY|HTTPS_PROXY|NO_PROXY"'
```

A blocked host should fail through the proxy; an allowed host should connect.

Managed runtime-endpoint preparation/readiness and native execution use
invocation-owned proxy endpoints even when the plan has no PostgreSQL endpoint.
This includes normal Terraform preparation after checkout custody validation;
initial Git bootstrap retains its existing separate endpoint lifecycle. Repeated calls against
a retained healthy consumer allocate independent endpoints and clean up only
their own listener. The existing shared listener is neither reused nor stopped
without ownership authority. Existing-listener refusal, source allowlist and
required bind validation remain unchanged; a missing or duplicate bind fails
before the preparation callback. Normal Auth preparation uses this same native
path; source tests do not establish credential hydration or provider readiness.

`make native-runtime-smoke` exercises both paths.

Nix:

Overlay runtime refs are intentionally overlay-local, for example
`./overlays/dev-all#default`. Automation must pass `--output-lock-file
/dev/null` when running overlay flakes directly. Do not commit generated
`overlays/*/flake.lock` files.

Decision: keep overlay flakes lockless. The root `flake.lock` remains the
single pin source; committing one lock per overlay would remove the warning but
would duplicate pins and create drift risk. The supported friction reduction is
to use devkit commands or smoke scripts, all of which pass `--output-lock-file
/dev/null`
for direct overlay checks.

Auth:

Codex and SSH state live under each agent home. For `dev-all`, the active
Codex home is repo-local:

- agent 1: `<dev-root>/<repo>/.devhome-agent1/.codex`
- agent N: `<dev-root>/agent-worktrees/agentN/.devhome-agentN/.codex`

The native state root under `.devkit/native-agents/<project>-agentN/` remains
for manifests, resolver state, broker metadata, and legacy imports. Native
prepare imports only missing Codex files from the old
`.devkit/native-agents/<project>-agentN/home/.codex` location; it does not
delete files or overwrite existing auth, config, sessions, logs, rollouts,
shell snapshots, or SQLite state.

To inspect the active state:

```bash
kit/scripts/devkit -p dev-all exec 1 --repo ouroboros-ide -- bash -lc 'printf "HOME=%s\nCODEX_HOME=%s\n" "$HOME" "$CODEX_HOME"; ls -la "$CODEX_HOME"'
```

Use the native reseed commands when auth needs to be refreshed:

```bash
kit/scripts/devkit -p dev-all codex-auth reseed 1 --repo ouroboros-ide
kit/scripts/devkit -p dev-all ssh-setup /path/to/id_ed25519 --index 1
```

## Add A New Overlay Flake

1. Create `overlays/<overlay>/runtime.nix`.
2. Create `overlays/<overlay>/flake.nix` as a thin wrapper around the root
   flake output for that overlay.
3. Add `runtime.flake: ./overlays/<overlay>#default` to
   `overlays/<overlay>/devkit.yaml`.
4. Add `runtime.codex_version` and `runtime.core_check`.
5. Add the overlay to `flake.nix` root outputs and to smoke scripts when it is
   intended to be part of the supported matrix.
6. Run:

```bash
nix --extra-experimental-features 'nix-command flakes' flake check
nix --extra-experimental-features 'nix-command flakes' develop --command nix/validate-overlay-runtimes.py overlays
kit/scripts/devkit --dry-run -p dev-all runtime-matrix --all --check
make overlay-runtime-smoke
make native-overlay-matrix
```

## Local And CI Gates

Cheap CI-facing gate:

```bash
make ci-cheap
```

Full local readiness gate:

```bash
make native-e2e-lifecycle
make native-overlay-e2e-matrix
make native-runtime-smoke
make postgres-broker-container-smoke
```

`make native-e2e-lifecycle` runs real native `up`, `status --ready`, `exec`,
stdin-driven `attach`, `scale`, and `down` cycles for `dev-all` and the
configured smaller overlay, defaulting to `ouroboros-static-front-end`.

`make native-overlay-e2e-matrix` classifies real overlays as `e2e-pass`,
`runtime-pass`, or `not-locally-runnable` with per-overlay evidence under
`/tmp`. It preserves the cheap CI boundary because full E2E coverage expects
sibling repository checkouts and creates temporary native Git worktrees.

`make postgres-broker-container-smoke` starts the Nix-built Postgres broker,
denies a Redis create request, pulls/creates/starts/inspects/deletes a real
Postgres container through the broker socket, and then cleans up.

For native sandboxes, the shared broker socket is host-only. The package-owned
launcher starts a per-agent Docker API proxy. A consumer that already owns an
exact managed container starts `postgres-broker sandbox-postgres-endpoint
<agent-docker-socket> <container-id>` and reads its JSON ready record. The
helper binds an ephemeral `127.0.0.1` port and tunnels only that container. A
lease is issued only for the exact broker-created container, its Postgres
`5432/tcp` binding, and the launcher-held run capability. Removing or replacing
the container invalidates the lease. This is not a general loopback, TCP, SOCKS,
or Docker socket forwarding path.

### Fixed Shadow controller-service-owner client projection

The accepted Product service-owner app is supplied by canonical WSL composition.
Devkit adds its fixed Unix socket and immutable `owner.json` only to
`dev-workspace` agent1 `shadow-throne-management` with the existing Management
controller profile. Source2 and other projects receive neither projection.
The installed NixOS static role selects the existing `bayesartre` peer and
`root` owner; no caller can choose accounts, paths, units or commands. Missing
role selection grants nothing; a selected role with absent/invalid socket fails
closed. The config remains a symlink into the already read-only Nix store so
the actual Product client can verify its immutable real path.

The owner unit keeps a root-owned, users-group runtime parent (0750) and socket
(0770), with its journal outside that runtime directory and outside the broker
store. The consumer receives no host manager bus or writable journal. Its
Product client verifies the server's kernel peer identity and uses only the
published fixed protocol. Source publication/package checks are not live
owner installation, impact admission or a restart receipt.

Broker cold start leaves the independent owner socket alive. An owner-unit
replacement retires its runtime inode: the normal owning controller/profile
lifecycle must rebind a fresh consumer rather than treating a retained socket
bind as live or retrying an uncertain restart with a new key. Pending journal
reconciliation remains with the accepted Product/Runtime contract.
## Selected fresh construction

Installed Fleet ordinary exact-target GUI start owns production invocation of
native prepare --repo ouroboros-ide --index N. Explicit selected construction
uses source defaults.selected_agents when present; defaults.agents remains the
contiguous prefix capacity for existing lifecycle/reset operations. A sparse
selection does not prepare its numeric holes or write the shared manifest.

Selected fresh construction validates the source-selected home and claims
the absent lane, state and lane-Git roots individually under reset coordination.
Fresh managed auth also requires an absent home. Otherwise the exact validated
native home may already exist. Never reuse partial or unfamiliar roots.
Construction uses normal source-owned Git/SSH and auth/config supply. It refuses
a retained history projection or an existing or inaccessible app-server socket
and imports no legacy context. A collision can leave partial effects. Managed
resume validates an already recorded generation separately.

On partial failure, have Environment immediately withdraw the allocation and
start replacement from accepted source, even on the same package. Never wait
for diagnosis, salvage or the previous holder.

In parallel, the supplier diagnoses from permitted evidence and corrects
generic defects on healthy supply, even if replacement is blocked. Never
repair or reactivate the failed allocation, even to collect evidence.
Reproduce only with separate authorization on fresh isolated supply.

Protect durable records in Beads. Never attempt to preserve unpassed work,
including by copying or snapshotting a workspace. Maintain independent custody
of all effects through settlement, including partial and uncertain effects.
Never repeat an uncertain effect.

Environment owns disposition of remaining roots. Never retry occupied roots as
fresh or bypass an installed refusal. Construction confers no additional
authority.

The private `selected-preparation.json` completion binds the created root
identities for ordinary same-target reconnection on healthy supply. CLI output
is text and cannot establish native topology or useful work.
Do not execute a development checkout/package as live Fleet authority.

