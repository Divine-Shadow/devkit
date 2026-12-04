# Fixed host payload-memory observations

The optional `hostPayloadBindingsPath` in the normal fleet diagnostics config
selects a separately maintained, absolute trusted binding file. It is independent
of the Scheduler publication, inventory SSH route, and guest execution context.
An absent or unqualified route leaves payload facts unknown. Configuring a path
is not evidence of installed host access or a permission grant.

Environment owns the actual source-derived host provider and qualified fixed
receiving entry, with existing Incus metadata and payload-cgroup read permission.
The consumer adds no sudo, Incus identity, group membership, trust enrollment,
guest execution, daemon, repair, start, scheduling or mode transition.

## Trusted binding and fixed call

The binding file has schema `devkit/fleet-host-payload-bindings/v1` and at most
eight `bindings`. The array must be explicitly present and non-null; `[]`
is a deliberate empty policy, while missing/null is unverified. Each object has an inventory `station`, `slot`, standard UUID-string
`workerUuid` and `workerGeneration`, `producerSha256`, independently qualified `receiverSha256`, immutable absolute
`readerPath`, explicit `stationPolicy`, public `receivingReceiptRef`, and optional
`expectedSource`.
The present Environment producer binds lowercase station names containing letters,
digits and hyphens, and supports the four standard string slots `1`
through `4`. Its source is an actual runtime/rootfs binding, separate from Git
revision, approved source, an installed CLI, or a Scheduler budget.

`readerPath` is an already qualified fixed HOST receiving entry supplied through
ordinary Environment adoption. Its regular executable must resolve entirely inside an immutable root-owned,
non-writable Nix store object and match the independently supplied receiver digest
BEFORE execution. A bounded isolated metadata/hash helper checks the canonical
path and opened file; mutable commission paths, profile aliases, writable files
and unqualified symlink targets are rejected before any receiver spawn. The
receiver digest is separate from the producer hash returned after a host read.
Both helpers use a fixed working directory and a small explicit environment;
loader, shell initialization, Python and Incus override variables are excluded.
Existing user/session transport references remain available to the qualified
fixed receiver without discovering or changing credentials.

The consumer invokes the canonical qualified executable with zero arguments and
one JSON line on stdin containing only station, slot, workerUuid,
workerGeneration, and optional expectedSource. The file and executable do not
come from public observation data. There is no command, socket, cgroup path,
credential, shell expression or discovery list in the request. A guest-context
path cannot be reused as evidence of a host read capability.

The file is loaded through the existing bounded regular-file helper during each
refresh. Duplicate or ambiguous fields, unknown members, wrong inventory names,
duplicate station/slot pins, malformed UUIDs, producer hashes or paths make this
refresh's payload source unknown. No earlier successful pin or observation is
reused as current after a missing, unreadable or changed pin. Selection filters
actual probes while retaining full-inventory validation of the supplied file.

## Provider result

The actual Environment wire schema is
`environment/product-worker-payload-memory/v1`, producer name
`fixed-incus-payload-memory-reader`. The consumer checks the qualified constructed
producer hash, readOnly flag, source clock within the actual caller bracket,
station/slot, exact UUID/generation and optional rootfs source, running Incus
binding, pre/post match, and explicitly present named-payload device AND inode.
Device 0 is valid; absent/null identity is unknown. An ordinary error-bearing
result cannot be accepted as a successful sample. The named path must be exactly
`/sys/fs/cgroup/lxc.payload.product-workers_product-worker-SLOT`; `init.scope`
and global host counters cannot substitute for it.

The provider reads the same host's fixed Incus socket and payload cgroup before
and after its sequential sample. The immutable constructor fixes host, station,
slots and socket. A package or source file alone does not establish installed
permission or a callable receiver. Actual publication, ordinary host adoption
and receiving are Environment's remaining supply until demonstrated.

A `payloadMemory` row reading exposes partial scoped observations with producer,
receiving receipt, exact worker identity, original observedAt and independent
controller verifiedAt. Counters include current/max, anon/file/kernel, swap
current/max, cumulative low/high/max/oom/oom_kill/oom_group_kill events, and both
some/full PSI avg10/60/300 plus totalMicroseconds. All four components of a
supported PSI row must be explicitly present and non-null. A missing/null raw
event cannot corroborate a named event counter; only that event becomes unknown. Finite zero, supported unbounded
`max`, and unsupported/unknown are distinct. Unsupported fields keep other valid
facts. Anon/file/kernel categories can overlap and are not summed. OOM counts
are cumulative for this payload scope, not a claim of a currently occurring OOM.

Configured Incus limits are displayed separately from public admitted phase
budgets. The rootfs source never fills Git or approved entry fields. Installed
entry and Source process remain explicitly unknown under this producer contract;
assignments, activity and availability retain their own independent sources.

## Refresh, policy and settlement

Initial frames and independent station/publication results do not wait for pin
I/O or slow host routes. At most four host reads run concurrently; each has a
20-second complete attempt bound: isolated receiver qualification, a separate
10-second receiver window around the provider's eight-second read, and managed
cleanup for both. The hash helper streams at most 64 MiB from the qualified store
file; it returns metadata/digest, not executable contents. Queued batches, pin I/O, Windows policy and process/pipe settlement are
included in the whole-cycle deadline, including timeoutSeconds=1. Every emitted
frame ages payload facts against the original source time. An expired sample is
historical even if another route later completes.

`stationPolicy` is an explicit Environment-supplied receiving fact: either
`windows-guarded` or `linux-only`. It is not inferred from an alias or a missing
map. A guarded station without its maintained Windows observation binding is
suppressed for ordinary Linux telemetry, worker/native reads and payload reads.
One refresh-local validated pin snapshot supplies this policy to all collectors.
Unmapped stations await the bounded policy read; an unreadable policy suppresses
them for this refresh. Mapped independent Windows facts and initial frames do not
wait for this file. Stations absent from a valid policy file keep their existing
collection behavior. A genuine separately qualified Linux-only capability can operate
without a Windows adapter; any existing Windows mapping or owner exclusion
still applies.

The existing Windows-only mode/inhibition/WSL check precedes every host Linux
read on guarded stations. VR, off, inhibited, contradictory or unconfirmed mode,
and explicit owner exclusions suppress the read without shared evidence writes
or durable invalidations. Unsupported stations remain unknown; no wake or repair
is attempted. The four VR lanes therefore remain Windows-only when suppressed.

The fixed receiver must settle its host-side descendants under its qualified
receiving contract. The consumer joins its own managed command group and bounded
I/O. A qualified `incus-query-child-not-reaped` result is fatal even alongside
cancellation or an expired sample: the terminal view is incomplete and watch
stops before another cycle. Ordinary unavailable bindings leave their own facts
unknown while independent healthy rows remain visible.

Local regression fixtures use in-memory observations and explicitly owned local
shell/sleep helper groups. Fixture utility paths are resolved from the declared
test inputs before constructing scripts; the production fixed environment is
unchanged in Nix sandbox tests. They query no host, Incus daemon, actual cgroup, guest,
station, model or credential service. Real idle/active/unavailable/VR receiving
still requires Environment's actual installed fixed route.
