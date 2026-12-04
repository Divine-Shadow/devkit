# Public resource profiles

`devkit/fleet-observations/v1` optionally contains `resourceProfiles`. Scheduler
owns the decisions and uses the existing locked
`devkit fleet-observations publish ABSOLUTE_JSON_INPUT` route. This adds no daemon,
process discovery, admission API, identity enrollment or execution command.
Unknown coverage is not idle, zero commitment, spare capacity or permission.
A complete frame means collection settled, not universal phase/actor coverage.

## Scope and planned budget

Each record has globally stable `profileRef`, accountable `ownerRef`, existing
`requestRef`, and `phaseRef` for one complete phase and its reachable suffixes.
Two serial CI/broker originals are one budget, not simultaneous operations.
`scope.kind` is `host-tools` or `worker`, with inventory `station` and explicit
`linuxPhysicalPoolRef` / `pairedWindowsPoolRef` from actual supplying metadata.
A carrier alias does not establish either pool. Refs do not introduce a registry
or enrollment requirement. Host tools omit worker identity; workers supply actual
`slot`, `workerUuid`, `workerGeneration`. A current worker observation additionally
joins its exact allocation/request and fresh incarnation.

Required integer `budget.linuxTotalBytes` is the planned TOTAL envelope including
ordinary roles/controls and reachable overlap charged once. Required
`externalIncrementalBytes` is additional headroom against the named Windows pool,
excluding already-counted WSL commitment. Explicit zero differs from missing.
These are not RSS, heaps, configured limits, measured usage or free memory. The
CLI lists pool refs and decisions; it does not sum budgets or admit work.

## Durable lifecycle and fresh observations

`state` is `prepared`, `queued`, `running`, `ended` or `unknown`. Prepared/queued
are demand only. Running requires actual `originalRefs` and public
`lifetimeReceiptRef`, but does not itself warrant current activity. Commitment
ends only at authoritative phase-end, superseding remaining-phase decision or
warranted fencing/disposal. End the old profile explicitly and use a distinct
profile for any real remaining phase. Unfinished business does not retain ended
heavy growth; controls/residency require their own actual scope.

`decisionAt` is the actual Scheduler decision time; `sourceObservedAt` is the
supplied phase/lifetime observation time. `publicReceiptRef` and optional
`receiptSha256` retain nonsecret evidence. Rendering never retimes them. Repricing
requires a new actual decision time. A profile ref cannot retarget owner,
request, phase, incarnation or pools. Successive original refs append.

Optional `observedActivity` has `status` (`executing` or `settled`), exact
`originalRef`, actual `observedAt` and public `receiptRef`, from a supported
owner/provider read. It ages via configured `staleSeconds`; expiry becomes
unknown and `needsReconciliation`, not zero use or release. Earlier serial
originals are historical; policy-suppressed worker observations cannot appear
current. Ended tombstones never expire into revived commitment. Scheduler and
Environment own finite reconciliation/recovery, not a permanent ticket hold.

Optional `source` has actual `observedAt`, public `receiptRef`, and supplied
`observedGitCommit`, `observedTree`, `sourceRoot` and/or `entryReceiptRef`.
These observations age independently. Git HEAD does not mean approved source,
accepted candidate, installed CLI, qualified entry or live process. Missing data
stays unknown. Existing Source/process and availability fields remain independent.

## Rollout and ordering

Adopt compatible readers/writers before live new fields. Without explicit new
input, JSON rows omit `resourceProfiles` and retain the legacy shape. Table and
terminal views label planned phase decisions and separately show source/pools.

The existing publication is limited to 2 MiB and this field to 128 records.
Parsing/indexing runs in the existing bounded background publication job. Strict
typed records reject unknown fields, case-equivalent/duplicate members at every
depth, future/invalid times and conflicting identities. Invalid records quarantine
their claimed profile refs while independent profiles/sources remain available.
Malformed whole fields make this source unknown. No private native binding,
credential, socket, arbitrary argv or executable is accepted.

The existing shared lock and atomic replacement remain the only update route.
Omission never erases another profile. Older exports cannot insert nonterminal
decisions; terminal updates remain durable. New observations preserve newer
activity/source evidence. Invalid explicit profile updates fail before replacing
the file; ordinary updates omitting this optional field preserve it and unrelated
withdrawals/coverage. No publisher failure changes an underlying actor.

The following is fixture-only, not live data or canonical pool naming:

```json
{
  "schemaVersion": "devkit/fleet-observations/v1",
  "generatedAt": "2026-12-03T12:00:00Z",
  "resourceProfiles": [{
    "namespaceRef": "fixture-stable-owner-pool-domain",
    "phaseSequence": 1,
    "profileRef": "phase:9a8017fcd886579e0d5d562413927b80ba0c216edfdabae90729215bbd31218f",
    "ownerRef": "fixture-scheduler",
    "requestRef": "fixture-request",
    "phaseRef": "fixture-complete-serial-operation",
    "scope": {
      "kind": "host-tools", "station": "fixture-node",
      "linuxPhysicalPoolRef": "fixture-linux-pool",
      "pairedWindowsPoolRef": "fixture-windows-pool"
    },
    "budget": {"linuxTotalBytes": 17179869184, "externalIncrementalBytes": 2147483648},
    "state": "prepared",
    "decisionAt": "2026-12-03T12:00:00Z",
    "sourceObservedAt": "2026-12-03T12:00:00Z",
    "publicReceiptRef": "fixture-only-preparation-receipt"
  }]
}
```

Real mappings, actual decisions, canonical publication, installed receiving and
ongoing owning updates are still needed for live coverage. The separately owned
host cgroup adapter is not activated by this field; its absence must not create
counters or block this independent decision-source construction.

Issued lifetime originals remain append-only through an `unknown` decision. Such
an intermediate decision does not turn the phase back into prepared or queued
demand. A merged record is validated again after retaining newer independent
observations, before any atomic publication replacement.

For worker-scoped profiles, current source and entry observations require the same
fresh exact allocation/incarnation and allowed observation policy as current
activity. A withdrawal, replacement, missing join, or policy suppression keeps the
reported source sample as history with unknown current qualification. The durable
phase decision and its budget remain visible. Ended phases expose source/entry
observations as historical; no current process or approved entry is inferred.

## Bounded completed-phase retirement

Every profile carries an immutable `namespaceRef` and positive `phaseSequence`.
The producer supplies a real monotone serial in a stable owner/ordering-scope
namespace across recurring phases. Neither clocks nor UUID order create serials;
`decisionAt` remains mutable lifecycle evidence. A namespace is not recreated per
phase, request, or implicit epoch reset. The same profile reference cannot change
its origin or exact scope.

The optional `resourceProfileRetirements` array holds at most 128 stable namespace
records. A record contains `namespaceRef`, `ownerRef`, the stable ordering `scope`,
`throughSequence`, actual `decisionAt` and `sourceObservedAt`, a public closure
`publicReceiptRef`, and optional `outstanding` exceptions. Each exception names
`profileRef`, `phaseSequence`, `requestRef`, `phaseRef`, and the complete exact
phase `scope`; the owner and stable ordering scope are fixed by the containing
retirement record. This is the Scheduler's explicit authoritative
assertion: all phases through the serial are ended except these exact retained
outstanding phases. Publishing a floor and newly covered outstanding records is
one locked atomic merge. A missing record cannot establish closure.

An advance cannot erase an issued or unknown phase: it must retain the exact
exception until the phase's authoritative end is accepted. An end removes that
exception and compacts its terminal row. No new origin or exception at or below
an already accepted floor can be introduced, including in a freshly generated
export. Retired terminal replay may be ignored; reactivation is rejected. Lower
floors, wrong owner/scope, implicit namespace reset, and time-regressing advances
are rejected. TTL and observation absence do not authorize retirement.

One older live exception can coexist with arbitrarily many later sequential
completed phases without retaining each terminal row. The bound still applies
to genuinely outstanding profiles: if 129 remain, publication fails and leaves
the last-good file intact. It does not evict work, assert free capacity, or deny
work admission. The ordering-domain bound is separate; adding domains indefinitely
is not a terminal-history compaction strategy. Scheduler owns its finite configured
namespace set and complete closure assertions. Readers validate these additive
fields before any real exporter starts publishing them.

The stable ordering scope contains `kind`, `station`, `linuxPhysicalPoolRef`,
`pairedWindowsPoolRef`, and (for workers) stable `slot`. It excludes worker UUID
and generation. A replacement in the same physical slot uses this same namespace
and a new serial. Each individual worker phase and its outstanding exception still
bind the full UUID/generation; current source/activity joins remain exact. Reusing
a namespace for a different owner/ordering scope, or introducing a second namespace
for the same owner/ordering scope, is rejected before the first floor as well as
after compaction. There is no implicit namespace or epoch reset.

`profileRef` is the canonical lifecycle key, not a display alias. It equals
`phase:` followed by the lowercase SHA-256 hex digest of the UTF-8 bytes
`<namespace-byte-length>:<namespaceRef>:<phaseSequence>`, where both numbers are
unsigned decimal without leading zeros. The namespace byte length is its UTF-8
length. Readers and publishers verify this derivation. Changing a serial while
retaining the old public reference is invalid even after its terminal row has
been compacted. Human request/phase labels do not grant lifecycle identity.
