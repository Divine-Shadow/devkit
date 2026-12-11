# Optional Scheduler observation publication v1

This additive input supplies the existing `fleet-diagnostics` assignments,
activity and scoped fit readings. Scheduler owns explicit publication after an
actual placement, supersession, withdrawal or supported observation. There is
no universal activity feed or dispatch prerequisite. An absent
publication leaves these fields unknown while host sampling continues.

The wire schema is `devkit/fleet-observations/v1`. The configured input is one
bounded read-only JSON document with `schemaVersion`, `generatedAt`, `coverage`,
`currentWorkers`, `placements`, `withdrawals`, `activities` and `availability`.
No input field is a command, credential, key enrollment or permission grant.
The file read starts alongside telemetry after the initial frame. A fixed internal
self-helper verifies the opened object is a regular file and bounds its output;
the existing managed process policy caps elapsed time and settles cancellation.
The cycle settles both source and telemetry before its final complete frame.

`coverage` lists inventory station names and the independently covered fields
(`assignments`, `activity`, `availability`). Each is `partial` or `none` in this
first version. Empty lists never prove that a station has no work or is idle.
Fields omitted from coverage remain unknown. There is no implicit full-fleet
coverage or negative inference from a missing actor.

Every current-worker observation has `station`, `slot`, `workerUuid`,
`workerGeneration`, `observedAt` and `receiptRef`. Environment supplies the current
incarnation from its receiving/projection and independently bound host transport.
These identifiers are source values, not consumer-created identities. A placement
or actor cannot describe a current worker unless its complete incarnation matches
a fresh current-worker observation. Conflicting current incarnations for a slot
remain unknown.

A placement has the same worker fields plus `requestRef`, nonempty `ticketIds`,
`ownerThreadId`, `observedAt` and `receiptRef`. Scheduler is authoritative for that
placement relation. Ticket IDs refer to actual Beads tickets; the relation does
not invent their business status or assignee. This first version publishes the
verified ticket-to-allocation relation, not a substitute for Beads business
fields. Beads remains authoritative for ticket status and assignee.

The current placement source is durable: an older decision remains applicable
until exact supersession/withdrawal or a conflicting current incarnation. Its
original `observedAt` is never renewed by worker refresh. Assignment readings
display that time as `sampledAt` and the independently matching worker time as
`verifiedAt`. Only the latter is subject to the configured short staleness limit.

An optional placement `activityTarget` carries `provider`, `target`, `threadId`,
optional `turnId` and `readBindingRef` from actual receiving. It is separate from
`ownerThreadId`, which may be a supervising owner rather than the native actor.

A withdrawal has the same allocation identity (request reference and complete
worker identity), `effectiveAt`, `disposition` and `receiptRef`. Disposition is
`withdrawn`, `superseded` or `ended`. It terminates only that exact allocation;
it does not release a physical worker or prove idle. A new attempt/generation
does not inherit an old assignment or turn. Reusing an allocation identity after
withdrawal requires a new request reference; it is not revived by republishing.

An activity observation has the allocation identity, `provider` (`app` or
`native`), `threadId`, optional `turnId`, `status`, `observedAt` and
`readBindingRef`, `target` and `kind` (`thread` or `turn`). The provider-qualified observation must match the placement's
actual actor/read binding supplied in receiving. A thread status is labelled as
a thread status; a turn status is labelled as a turn status. Neither describes
CPU use, worker readiness or availability. Completed/failed/interrupted turns do
not release their placement. Unsupported or unmapped lanes remain unknown.

The maintained native seam is `fleet app-rpc thread-turns-list --target TARGET
--limit 1 --items-view notLoaded THREAD_ID` (`thread/turns/list`). Public App
readers cover explicitly mapped App actors. Publication may contain their actual
observations. The reader does not scrape sessions or invent a Go-to-App bridge.
Read-binding references are data about an existing supported reader, never
executable text. The configured publication reader invokes no native command;
no automatic polling of unqualified native targets is enabled. A turn status is
`inProgress`, `completed`, `interrupted` or `failed`; a thread status is `active`
or `idle`. An idle thread never proves an idle worker.

Availability is a separate Scheduler observation with complete worker identity,
`workload`, `scope`, `fit` (`fits` or `does_not_fit`), `observedAt` and `receiptRef`.
It is a scoped fit observation against actual demand and commitments, not a
universal available flag or permission to dispatch. Placement, turn state and
guest memory do not manufacture it.

`generatedAt` describes export time. It never renews any source `observedAt` or
withdrawal `effectiveAt`. Existing configured staleness applies independently to
worker, actor and fit observations; retained placement decisions use the durable
semantics above. A terminal disposition never expires into a revived allocation;
an invalid terminal record conservatively quarantines its exact identity.
Future, malformed, expired, mismatched or withdrawn evidence cannot become a
current assignment/activity/fit reading. One field's failed source does not
erase other independent readings or stop Linux/Windows telemetry. Every refresh
reads one coherent bounded publication; it does not merge older frames into a
current allocation.

With trusted Environment `currentWorkerBindingsPath` configured, the normal
fleet refresh independently samples the supplied fixed receiving routes and
atomically merges only current-worker observations. Explicit Scheduler updates
must use `devkit fleet-observations publish ABSOLUTE_JSON_INPUT`: it validates a
v1 input and merges exact placement identities and withdrawals through the same
bounded locked helper. Omitted allocations/withdrawals are retained; supersession
therefore requires an explicit terminal for the old allocation. An incoming
placement never removes a retained terminal. Scheduler export `generatedAt`
orders explicit updates separately from worker merge time in retained
`schedulerUpdatedAt`. Repeating an older/equal export does not replace placement
or coverage decisions. New exports merge actor/fit rows at their exact source
identity and preserve the newer `observedAt`; omitted rows expire normally.
Ordering validates typed identities and source times first. Missing and empty
optional turn IDs are the same identity; invalid future rows cannot displace a
valid retained row or block a later valid update.
Exact placement decisions and terminal dispositions retain their newer source
times. Worker
samples in an explicit decision input are not treated as newly observed workers.
The publisher requires an existing valid stable publication and configured path.
Source timestamps are preserved; `generatedAt` records only the merge.

Persisted `workerInvalidations` retain exact-incarnation `before` cutoffs. A
sample at or before that cutoff cannot resurrect the deleted observation after
waiting on the lock. A genuinely later successful guest read can recover it.
The combined publication and each retained list remain bounded (2 MiB/512 rows).
If a deadline prevents persisting one route's invalidation, that route is unknown
in the current view while unaffected last-good rows remain visible. Real managed
cleanup failure still returns nonzero and an incomplete frame.

Activity and fit sets expose fresh rows in `observations` and retained expired
rows separately in `staleObservations`. The station field is current when at
least one independently matched observation is fresh; an old turn or workload
scope cannot make a later fresh identity stale. Each row keeps its original
source timestamp. Immutable expiration ordering is prepared at ingestion, so a
frame uses a binary-search boundary rather than rebuilding global indexes or
scanning every observation. Once all rows expire the field is stale.

Cancellation before atomic replacement leaves the old file intact. Cancellation
after replacement may report failure even though the complete new file is already
visible; re-reading and repeating the same exact typed decision is safe. No partial
JSON is published. A killed writer leaves at most one bounded reserved pending
file, reused under the lock. File locking and automatic worker publication are
supported on the supplied Linux tools lane; unsupported platforms fail explicitly.

Scheduler's first concrete positive binding is the actual Derp2 `derpinator`
slot 2 receiving, UUID `88e771bc-8b9d-4cb1-b04d-89c85e808961`, generation
`70adb2ed-c8cf-431d-b046-42713c0d280f`. Its physical turn stays unknown until a
matching live observation is supplied. The ended KVK C1 attempt is a withdrawal
case only for its exact request and generation. Neither example is a fresh live
publication by virtue of appearing in documentation or a fixture.

Before live coverage is claimed, Scheduler supplies an actual export with current
receiving and supported activity observations. Consumer fixtures prove decoding
and failure behavior, not live coverage. Normal independent review, full local
CI, publication and canonical installed receiving remain required for code changes.

## Optional owning native association and guarded reader

The native provider emits `fleet/native-activity-binding` on its own invocation
stream after a confirmed Root start. The maintained owning carrier may consume
that event from its known stream; the collector never discovers or scrapes logs.
The carrier supplies inventory `station`, `slot` and `requestRef` from its
independently verified intake. The public event is an association, not activity.

The fixed host entry is:

```sh
devkit fleet-observations publish-native-binding < lifecycle-input.json
```

One bounded input object contains numeric `schemaVersion: 1`, `operation` (`bind`
or `retire`), `station`, `slot`, `requestRef`, `association` and `observedAt`.
A retirement also contains `disposition` (`ended` or `unavailable`). The
association preserves every event field: numeric `schemaVersion: 1`, `provider:
"native"`, `target`, `workerUuid`, `workerGeneration`, `workspaceId`, `root`,
`threadId`, `turnId`, `readBindingRef` and `associatedAt`. It contains no socket,
endpoint, executable, credential or private Source binding.

The publisher validates a bind against the active exact Scheduler allocation
and the independently configured Environment worker/workspace/root pin. A known
contradictory current incarnation or explicit actor target is rejected. When the
worker sample is absent, the association is stored inert; it cannot supply a
status until a genuinely fresh matching worker observation exists. The carrier
does not poll for a worker sample or delay its native actor.

`nativeActivityBindings` retains one latest association or exact terminal/conflict
record per allocation. `associatedAt` orders associations; `observedAt` remains
the actual carrier event observation time. Exact retries do not retime evidence.
An exact retirement works without a current worker read. A delayed bind cannot
revive its tombstone, and an old retirement cannot remove a newer successor.
Same-time conflicting associations are unusable. Loss of transport or carrier
custody marks the association unavailable; it does not manufacture a completed
turn, release the worker or withdraw its Scheduler placement.

The publisher runs stdin, file reads, lock, merge and replacement in the same
bounded managed self-helper used by the other writers. It accepts at most 8 KiB
of input and changes only native association state and export metadata. It never
changes Scheduler coverage, placement/withdrawal records or `schedulerUpdatedAt`.
Publication failure must preserve the carrier's original stdout, exit and cleanup.
Carrier activation requires its own maintained implementation and qualification;
this command does not install a carrier hook or start an actor.

Environment may add `workspaceId` and optional `nativeActivityExecutable` to a
trusted current-worker receiving binding. The latter is the exact compatible
installed guest `/nix/store/.../bin/product-worker-codex-server`, supplied after
ordinary coherent receiving. Publication data cannot choose that executable or
retarget the context. The collector invokes only the supplied guarded context,
that immutable executable, and literal `--read-activity`, sending the unchanged
association values as one JSON line of at most 4096 bytes including its newline.

The existing provider privately checks worker/workspace/root and its verified SDK
peer before and after fixed read-only calls. Its SDK read has an 8-second/256-KiB
budget. The collector additionally applies a managed deadline and bounded output.
Only an exact association echo with `kind: "turn"`, genuine source `observedAt`
and `inProgress`, `completed`, `failed` or `interrupted` is accepted. Exit 69,
missing/incompatible pins, changed incarnation/root, withdrawal, ambiguous binding,
invalid output or cleanup failure never becomes activity. No SDK reply bodies or
private listener/process information leave the fixed reader.

Accepted reads are separate observer-owned `nativeActivityObservations`, each
with `station`, `slot`, `requestRef`, the unchanged `association`, `kind`, `status`
and `observedAt`. An observer-generated `readerBinding` fingerprints the trusted
worker/workspace/root/immutable-reader configuration used for that observation.
This is nonsecret cache provenance, never a permission or an input command.
Cached automatic activity is historical/unknown until THIS refresh has loaded
a compatible matching trusted pin. Missing, unreadable or changed pins cannot
make a retained sample current. Original source times remain visible in
`staleObservations`; no timestamp is fabricated to classify that history.
Their partial activity coverage is independent of Scheduler's
coverage and decision clock. Native read failure cutoffs prevent a delayed older
response from restoring an invalidated sample. New worker/association generations
do not inherit old status. Superseded association samples are discarded; final
reader evidence for an exactly ended association can retain its original source
time under ordinary expiry. An `ended` event without such reader evidence supplies
no completed status.

Scheduler activity is filtered by Scheduler's own field coverage before union
with automatic native observations. A pending or ended association without a
reader observation supplies no activity coverage and cannot re-enable retained
Scheduler rows whose activity coverage is `none`. Publication and independent
telemetry/Scheduler readings are emitted before optional pin-file I/O settles.

Metadata and native reads run independently in the existing refresh, with at most
four managed reads of each kind and eight of each per cycle. Healthy updates reach
the view while unrelated reads remain pending. Publication merges stay serial and
atomic; failed scopes are quarantined across subsequent updates in the same cycle.
All local reader groups settle before the cycle completes. Native cleanup failure
keeps the final frame incomplete and returns nonzero. There is no new daemon,
model worker, arbitrary input command, admission service or automatic deployment.

## Fixed-owner transport wire compatibility

The bounded native notification projection accepts the genuine
`fleet/native-activity-binding` notification and retains its original `params`
JSON bytes for the native reader's stdin. The full notification remains a
separate provenance artifact. The reader takes the association object, not the
notification wrapper. Projection does not invent fields, normalize source times,
admit a placement, or prove a current actor.

The fixed Controller transport returns an outer `success` flag, exact
`workerIdentity` tuple and `authoring` result alongside independent public fit
metadata. Outer success is not activity. Only `authoring.exit=0`,
`privateBodyExported=false` and exact `nativePublicMetadata` matching the original
association may become a native observation. Exit69 with the declared unavailable
status remains unavailable, with no sample. Source `observedAt` is preserved;
existing freshness rules still decide stale/current. Duplicate keys, missing
required values, mismatched identities, unknown native statuses and bounded-JSON
violations refuse.

These conversion helpers do not select or invoke a transport, add a diagnostic
configuration field, publish observations or bypass the current worker/placement
join. A future configured route must consume the qualified owner entry and its
whole-phase admission, transport lifetime and receiving result through the
normal source workflow. No arbitrary command selection comes from event data.

### Configured fixed-owner public result receiving

The existing `currentWorkerBindingsPath` file may opt one binding into received
public result mode by declaring `nativeActivityResultPath` and
`nativeActivityNotificationPath`. Both must be canonical absolute public file
paths. `receivingReceipt` names the actual owner receiving receipt;
`nativeActivityExecutable` remains the actual immutable native reader pin.
The binding retains the normal exact `station`, source-owned string `slot`,
`workerUuid`, `workerGeneration`, `root` and `workspaceId`. In this mode omit
`receivingDirectory` and `context`: they are not manufactured legacy descriptors.
Mixed legacy/result bindings refuse. Other legacy bindings retain their existing
fixed context and receipt geometry unchanged.

Environment supplies the original complete notification and the actual received
Controller result as regular public files. Devkit's bounded managed self-reader
polls those files; it never invokes the Controller route, starts a native actor,
changes fit, or refreshes the underlying result. The owner remains responsible
for the real read's qualified transport, current guards, result receiving and
lifetime. Local telemetry/Windows exclusions and existing mode guards apply.

A fully successful result must match the configured worker and original
association. Its `nativeLinuxSampleAt` supplies worker verification time, and its
native sample's `observedAt` supplies activity time independently. Reading a file
again renews neither. Unavailable69, missing/invalid source or absent verification
time cannot refresh worker identity through this mode. Publication writes and
failure cutoffs use the existing atomic worker/native update paths. A current
Scheduler allocation and active exact native binding are still required before
activity reads are scheduled and admitted. Withdrawn allocations never revive;
this mode does not publish assignments or availability.

Owner input is incomplete until all three real public paths (notification,
received result, receiving receipt) and the exact binding are supplied. A source
fixture, transport success flag, prepared route or a configured path is not live
qualification or evidence that a read ran.

The two public input files use a dedicated managed no-follow reader on the Linux
Controller family. It opens the final component with `O_NOFOLLOW|O_NONBLOCK`,
requires a regular bounded opened object and compares its identity to the path
before/after reading; replacement or a final symlink refuses without returning
bytes. Unsupported platforms refuse this optional mode. Legacy publication and
fixed-context readers are unchanged. Managed cleanup errors remain classified
through both the worker and native wrapper chains, keeping receiving incomplete
rather than treating failed cleanup as ordinary unavailable data.
