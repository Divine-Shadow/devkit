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
