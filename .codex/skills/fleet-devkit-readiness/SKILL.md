---
name: fleet-devkit-readiness
description: Maintain and verify the generic Devkit agent runtime substrate, including its Nix toolchain, compiled devctl entrypoint, Git/OpenSSH, bwrap/proxy, Codex auth/config hydration, worktrees, process supervision, and real readiness checks. Use when a fleet consumer cannot launch or run reliably through the canonical packaged Devkit path.
---

# Fleet Devkit Readiness

Read `AGENTS.md` and maintain the applicable ExecPlan from `.agent/PLANS.md`.

## Boundary

Keep Devkit Product-agnostic. Devkit supplies generic tools and lifecycle
mechanics; it does not select or acquire Product source to derive a runtime,
build Product JARs, publish Product identity, or choose among Product artifacts.
The authoritative Nix composition consumes one accepted Product revision and
combines its outputs with the generic Devkit package.

Devkit may use package-owned Git/OpenSSH to create the writable checkout for an
already-composed writer. That checkout is disposable computation, not the
source of the runtime that launches it.

## Workflow

1. Distinguish a lost client from failed supply. Reconnect normally to a known
   healthy assignment. Correct implementation failures in place on healthy
   supply. Leave unknown occupants untouched for Environment.
2. For failed or degraded disposable supply, including partial
   construction, have Environment immediately withdraw the allocation and
   start replacement from accepted source, even on the same package. Never
   wait for diagnosis, salvage or the previous holder. In parallel, the
   supplier diagnoses from permitted evidence and corrects generic defects on
   healthy supply, even if replacement is blocked. Never repair or reactivate
   the failed allocation, even to collect evidence. Protect durable records in
   Beads. Never attempt to preserve unpassed work, including by copying or
   snapshotting a workspace. Maintain independent custody of all effects
   through settlement, including partial and uncertain effects. Never repeat
   an uncertain effect.
3. When separately authorized, reproduce on fresh isolated supply through
   `kit/scripts/devkit`, which must exec the packaged `kit/bin/devctl`. Locate
   the first failure in immutable executable selection, Git, SSH, proxy,
   sandbox, credential hydration, worktree construction, process supervision
   or readiness.
4. Repair the generic source on healthy supply. Preserve authorization,
   isolation, credentials and installed refusals. Keep one supported path
   without fallbacks, caller-selected executables, ambient `PATH` selection
   or Product-specific compatibility branches.
5. Rebuild and converge through the approved release procedure. Verify the
   actual operation and report its result. Status, documentation, package
   availability and fixtures alone cannot establish useful work. Reuse
   unrelated healthy supply after its ordinary inexpensive identity checks.

## Verification

- `nix flake check --show-trace` passes for Devkit.
- The generic `dev-all-runtime-bundle` exposes `bin/dev-all-runtime-tools` and
  `kit/bin/devctl` and contains no Product artifact or source-selection
  authority.
- Relevant real Git/SSH, proxy, bwrap, auth, worktree, process, and readiness
  paths execute successfully for the consumer being repaired.
- A Product-environment deliverable is credited only by its owning lifecycle
  gate, not by Devkit checks alone.
