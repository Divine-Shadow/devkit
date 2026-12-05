# Source-selected shared broker socket namespace

An optional `broker.socket_namespace` in the owning overlay separates the
shared broker's alias namespace from `native.host_root`. The latter continues to
select agent/worktree/state geometry. This field moves no mount, home, checkout,
working directory, endpoint, service or broker state.

For example, a **synthetic** source composition may declare:

```yaml
native:
  host_root: /srv/station/roles/local01
broker:
  socket: .devkit/native-broker/broker.sock
  socket_namespace:
    host_root: /srv/station/roles/local01
    sandbox_root: /workspaces/dev/roles/local01
```

The host socket is `/srv/station/roles/local01/.devkit/native-broker/broker.sock`;
its broker-policy alias is
`/workspaces/dev/roles/local01/.devkit/native-broker/broker.sock`. This describes
the socket namespace selected by that composition, not the per-agent checkout
mounted at `/workspaces/dev`, and not a new bind mount or accessible host root.
The actual Environment constructor must bind the real owning service/namespace
declaration; an observed alias string or this example is not that declaration.

Both namespace roots must be canonical absolute paths. `host_root` must strictly
contain the resolved host socket; `sandbox_root` must be within `/workspaces/dev`.
Partial, relative, noncanonical, equal-to-socket and outside-socket geometry is refused
before broker lifecycle operations. Alias-list delimiters cannot occur in these
paths. There is no corresponding CLI flag or environment variable. Native
lifecycle, native execution and standalone broker commands use the same runtime
normalization. Without the selector, the established alias relative to
`dirname(native.host_root)` (or the ordinary Devkit root) is unchanged.

The selected alias still has to match the **complete** retained policy, including
socket, immutable broker binary, upstream, allowed images, pull and logging
settings. A linker-selected station owner still validates the request's complete
policy before binding. This feature neither imports live state as authority nor
makes an alias mismatch compatible. PID/start identity, socket inode, lifecycle
locks and functional readiness checks remain in force. Product agents retain
only their existing per-agent broker capability socket.

A refused prepare may already have materialized owned worktree/home/state.
Publishing this selector does not reset those roots, replace a shared service,
claim preparation complete or authorize an unchanged retry. Environment owns the
ordinary coherent constructor, existing-root custody and actual consumer receiving.
Other roles and ordinary direct-input/managed-auth generation checks are unchanged.

Changed source requires affected independent review and both complete normal
Devkit gates: `make ci-cheap` and `make postgres-broker-container-smoke`, on the
exact subject. The existing hosted workflow supplies their own isolated runners;
there is no output dependency requiring the two jobs to be serialized. This
Devkit-only change does not require repeating unchanged Fleet source checks.
