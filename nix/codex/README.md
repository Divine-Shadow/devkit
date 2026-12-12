# Codex 0.177.3 production package

Devkit and WSL both use `packages.${system}.codex`. The worker wrapper runs
`bin/codex app-server` from this output. The runtime shell selects the same
package. Use the shared output for downstream pins.

The [bundled catalog](https://github.com/openai/codex/blob/rust-v0.177.3/codex-rs/models-manager/models.json)
lists `gpt-6.3-astra` and supports `ultra`. Select the effort explicitly for
Astra Ultra assignments. The catalog defaults to `low`. A provider can supply
different model metadata at runtime.

## Source and resources

The non-flake `codex-source` input selects
[OpenAI's rust-v0.177.3 release](https://github.com/openai/codex/releases/tag/rust-v0.177.3)
at `58a34cdec07973026e933ce8ee6d436df11d22b9`. Upstream now emits the outer
web-search item `id` and a separate `call_id`. It serializes and decodes both
start and completion events. The test-only `web-search-json.patch` checks each
raw line for the two distinct identities and rejects a duplicate outer key.
The strict governance parser remains unchanged.

The upstream `codex-rs/default.nix` builder uses Rust 1.99.1 from the production
`codex-rust-overlay`. The override builds only the `codex-cli` binary. It replaces
the builder's computed `cargoDeps` with the normalized release lock and fixed
Git inputs. The lock updates only the 180 local workspace version labels from
0.0.0 to 0.177.3. Its SHA-256 is
`65c0f74aa70fa209494a5e36fe77c858ed334d95af9ef06d6eec93e7aeb39733`.

MXC 1.1.0 checks its generated bindings against its own upstream workspace lock.
The vendor overlay supplies `src/Cargo.lock` from the locked MXC revision
`c66201839d63cae2239db5e92f1f1d6076cf5181` beside the vendored crate.
It checks the Windows dependency against both the release lock and normalized
manifest. Keep that check because the shared lock contains multiple Windows
versions.

The matching official Linux package supplies code-mode-host, exec-server,
ripgrep, bubblewrap and voice resources. Assembly replaces only `bin/codex`
with the source build. The optional native-tool witness retains its previous
source, Rust overlay and helper bundle.

## Qualification

Run upstream Rust formatting and the complete `codex-exec` crate suite on the
patched release, including the raw JSONL identity regression. Build the actual
package on the native builder with
`nix build --output-lock-file /dev/null .#packages.x86_64-linux.codex`.
Assembly checks the version, app-server interface and resource layout.
Inspect `share/codex-source/source.json` for the upstream
revision, test patch, normalized lock, Rust version, target and official
bundle. Match `binary.sha256` to the assembled executable.

Complete independent review, Devkit CI and publication before adopting the
revision through WSL's `disposableWorkerDevkit` input and lock. After the
worker transport check and deployment, confirm useful shared-server child
work. Check model availability and the configured and observed reasoning
effort separately. Product's typed model admission is a separate dependency.
