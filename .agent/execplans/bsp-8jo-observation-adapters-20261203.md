# Fleet diagnostics: enrolled aliases and maintained Windows status

Extend deployed f7f032d9 without changing its legacy JSON meanings. The canonical
inventory owner may explicitly select an already enrolled host-key alias for a
verified endpoint. Bind that alias consistently to trust lookup and SSH.

Optionally map inventory rows to the existing four-station fleet-mode config.
Use only its fixed read-only status producer, independently of Linux collection.
Hostname-bound Windows response means responding; successful WSL observation
means off or present, never distro readiness or placement availability. Missing,
malformed, failed or cancelled reads remain unknown. Keep enrolled trust and
configuration ownership unchanged; no wake, mode transition or repair.

Validate explicit alias lookup and actual local OpenSSH argument parsing,
hostname/boolean/domain-error interpretation, failed Linux with live Windows,
explicit binding validation, partial failure, bounded cancellation and settlement.
Then obtain independent whole-candidate review and run the ordinary full local
ci-cheap and separate postgres-broker-container-smoke gates serially through the
existing supplied runtime. GitHub Actions is not a CI gate.

Publish through the normal source route after gates pass. Environment owns
canonical installed binary, inventory endpoint/alias and optional status config
adoption. Receive a real installed Scheduler run showing verified GLaDOS alias
collection and independent Talos/Lich Windows observations alongside Linux probe
failures. Return actual live scope and unsupported producer contracts directly to
Management. No all-station success or business availability claim follows.
