# bsp-8jo configured-probe reporting correction

Management commissions the correction after observing a live Talos host/running
WSL beside a failed configured Linux SSH route. Preserve deployed revision6f72,
the existing inventory and independently enrolled trust. Alternate GLaDOS endpoint
discovery is evidence pending its owning inventory/identity verification; no route
adoption, trust enrollment, wake, restart or live probing is part of this change.

## Meaning and implementation

Add independent hostObservation, wslObservation and configuredSsh readings. This
collector has no maintained host/WSL adapter, so production leaves those fields
explicitly unknown. It does not turn inventory annotations, forwarded snapshots or
a verified guest sample into a physical-host or WSL-mode observation.

configuredSsh carries the endpoint, checked observation time and finite probe
outcome. Successful samples preserve source timestamps. Failed route, timeout,
connection refusal, host-key/authentication diagnostic, invalid data, cancellation,
output-bound and managed-cleanup results do not imply host-off, WSL-off, idle
capacity or task completion. Diagnostics are bounded, C-locale and never exposed.
Only SSH's failure exit255 selects diagnostic categorization; other failed
commands stay conservative. Existing execx managed process-group cleanup is reused.

Retain legacy reachability JSON states as configured-SSH compatibility output.
The terminal instead labels host, WSL and configured SSH explicitly. Availability,
assignments and activity remain independent and unknown without maintained feeds.

## Validation and delivery

Focused fleetdiag tests cover an actual local failed probe beside independently
confirmed live-host/running-WSL fixtures, terminal/legacy JSON behavior, conservative
diagnostic classes, bounded stderr and deadline cancellation. No network/credential
probe is used. Existing source freshness, trust, partial-result and CLI cases remain.

Use the supplied ordinary whole workflow: runtime-tools Go focused checks and
canonical build, independent complete-candidate review, then unchanged normal
run-full-ci ci-cheap and serial postgres-broker-container-smoke. The broader route
retains full source Go tests, maintained Nix fixtures, VM checks, flake checks,
overlay/runtime guards and scoped container cleanup. Existing max-jobs1/cores2
controls remain; no new worker/model or per-stage allocation packet is required.
GitHub Actions is not this task's CI authority.

Return actual review/local-CI/publication results to Management. Installed adoption
uses the existing canonical Environment owner route and applicable authorization;
do not overwrite the prior deployed receiving or claim installation from source.

## Current candidate

Source branch bsp-8jo-probe-reporting derives from published master6f72. Six
operative source/test/doc files implement this bounded reporting correction; this
plan records scope. The initial focused fleetdiag suite passed0 (0.123s), followed
by an additional conservative exit-code regression before final validation.
