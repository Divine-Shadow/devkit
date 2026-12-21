# Devkit

Devkit runs project agents through Nix flakes and the native devkit sandbox. The supported entrypoint is `kit/scripts/devkit`, which execs the compiled CLI at `kit/bin/devctl`.

## Requirements

- Nix with flakes enabled.
- Bubblewrap for native sandbox launch.
- A host container daemon only when a native overlay intentionally uses brokered OCI access, such as testcontainers through the devkit broker.
- `tmux` for terminal sessions.

Build the CLI once:

```bash
make -C cli/devctl build
```

Run commands through the wrapper:

```bash
kit/scripts/devkit -p dev-all up --repo ouroboros-ide --count 2
kit/scripts/devkit -p dev-all status --repo ouroboros-ide --ready
kit/scripts/devkit -p dev-all exec 1 --repo ouroboros-ide -- bash -lc 'codex --version'
kit/scripts/devkit -p dev-all ensure-ready --repo ouroboros-ide --runtime-only
kit/scripts/devkit -p dev-all down --repo ouroboros-ide --count 2
```

If `kit/bin/devctl` is missing or not executable, the wrapper fails loudly and prints the build command. It does not silently choose another implementation.

## Runtime Model

Each supported overlay declares an overlay-local `runtime.flake` in `overlays/<project>/devkit.yaml`, for example `./overlays/dev-all#default`. The root flake still exposes compatible shells for direct Nix use, but devkit runtime metadata is one flake ref per overlay.

Native agents use per-agent worktrees and state directories under the dev root.
Each lane also owns a distinct bare Git common repository at
`agent-worktrees/.devkit/git/agentN/<repo>.git`, so branch refs, worktree
registrations, indexes, and Git transaction locks remain lane-local. The
sandbox binds only the host paths needed for the selected plan, seeds Codex and
SSH state into the agent home, and exposes OCI API access only through
configured broker sockets.

`packages.<system>.dev-all-runtime-bundle` is deliberately Product-agnostic.
It contains the compiled Devkit controller and generic `dev-all` tools,
including Codex, Git/OpenSSH, Java/SBT, bubblewrap, and the proxy clients. The
authoritative WSL/Nix system composes that package with artifacts derived from
one accepted Product revision. Devkit does not select Product source, build
Product JARs, or emit a second Product runtime manifest.

For day-to-day operations, see the native runbook:
`kit/docs/native-operator-runbook.md`.

## Common Commands

- `up`, `down`, `restart`, `status`, `logs`: native lifecycle.
- `scale`: resize a native agent set.
- `exec`, `attach`: enter a native sandbox for an agent index.
- `ensure-ready`: run runtime or repo readiness checks.
- `native plan`: inspect the computed sandbox plan.
- `runtime-matrix --all --check`: validate overlay-to-flake metadata.
- `nix run .#management-inspection`: explicitly refresh or enter a read-only,
  revision-identified source view for Management inspection.
- `preflight`: check host prerequisites.
- `verify-all`: run the supported verification flow for configured overlays.

## Verification

The primary local gates are:

```bash
make -C cli/devctl build
make -C cli/devctl test
nix flake check
make overlay-runtime-smoke
make native-overlay-matrix
make native-e2e-lifecycle
make native-overlay-e2e-matrix
make native-runtime-smoke
make postgres-broker-container-smoke
make retired-runtime-guard
make nix-overlay-runtime-guard
```

The source-checkout Go suite needs Go, Git, OpenSSH, SQLite, GNU tar and
util-linux. `make -C cli/devctl test` builds `.#native-reset-test-config` and
passes its immutable path as `DEVKIT_TEST_NATIVE_RESET_CODEX_CONFIG_SOURCE`.
For direct `go test` invocations, supply that same package output explicitly.
Only the integration binary linker consumes its test-owned GUI projection
manifest; production still selects the fixed manifest and validates the
source's store path, geometry, hash and bytes. The portable Nix Go check does
not replace the source-checkout integration and configuration tests.

Historical migration notes live under `documentation/archive/compose-retirement/`. They are retained for context and are not supported runtime documentation.

## Source-selected native allocation and managed Git

The Environment composition selects the allocation, execution host, worktree and
retained home/state. The native plan validates and translates that selection,
including target/config identity, physical/logical geometry, Git and writable
mount relationships. Managed Git consumes that validated relationship and the
existing package-owned SSH authority; it must not independently choose an
allocation by assuming a historical physical parent-directory prefix.

For an independent Product allocation, select the applicable isolated workspace
constructor and its matching immutable target projection together. Verify the
effective typed selection against the assigned physical worktree, home and
state. Maintain isolation throughout use. A caller argument alone cannot
update the declaration. The fixed target manifest and immutable config are
reselected before consumption. Caller SSH command/variant, home or known-host
substitutions remain refused; keys, trust and the current execution connector
remain owned by their existing suppliers.

Qualification must exercise the actual composition-to-plan-to-consumer join,
including adverse target/config/home/state/Git/mount cases. A synthetic class
label is not source admission. A component success also does not initialize a
parent's cached MCP relationship: the receiving owner must use its supported
session/connection lifecycle, receive actual governance tools and a real
child/caller/result, and return that result to the owning parent. Preserve the
distinction between source review/build, component qualification and receiving.
