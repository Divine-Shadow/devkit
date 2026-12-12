{ pkgs, source, rustOverlaySource, officialCodex, version }:
let
  rustVersion = "1.99.1";
  rustPkgs = import pkgs.path {
    system = pkgs.system;
    overlays = [ (import rustOverlaySource) ];
  };
  rust = rustPkgs.rust-bin.stable.${rustVersion}.minimal;
  rustPlatform = pkgs.makeRustPlatform { cargo = rust; rustc = rust; };
  cargoLock = {
    # The release workspace uses 0.177.3. Its lock still labels its 180
    # workspace members 0.0.0. Only those labels are normalized in this lock.
    lockFile = ./Cargo.lock;
    outputHashes = {
      # V8 fork moved. Tree 93a3f41c and every submodule pointer are unchanged.
      "v8-152.2.0" = "sha256-y7tZjz7gEBgxhllKWMTEn0VlCDF/NQrdORYeZBOLEU4=";
      "mxc-sdk-1.1.0" = "sha256-74e6KZTaErXycDIB5LxQduNvLhv1ULHlHmjmEW7sNmk=";
      "h3-0.0.8" = "sha256-fgE0AMj5d4iattTC/yQwnACV8uEu+KR7wD29xfEm8M0=";
      "crossterm-0.29.0" = "sha256-XI1HM9xpS152Fx49TEvnnXNOJ7ikKWVQaYDxg+/ngOg=";
      "nucleo-0.5.0" = "sha256-Hm4SxtTSBrcWpXrtSqeO0TACbUxq3gizg1zD/6Yw/sI=";
      "nucleo-matcher-0.3.1" = "sha256-Hm4SxtTSBrcWpXrtSqeO0TACbUxq3gizg1zD/6Yw/sI=";
      "rmcp-3.6.0" = "sha256-yuWdAHp7ow5RkhQfnjot3Zxy17iGnkGdGYRB3T0kUgQ=";
      "runfiles-0.1.0" = "sha256-uJpVLcQh8wWZA3GPv9D8Nt43EOirajfDJ7eq/FB+tek=";
      "sqlx-core-0.9.0" = "sha256-kLvUfUy6vmL9LYU7nzHv+iB6cIJm2CjDf9Yo6wpWrWg=";
      "tokio-tungstenite-0.28.0" = "sha256-fTNFTRNKyV6gwpoYzqKfBG1VKbF5Foh3OLwj9gkf44M=";
      "tungstenite-0.27.0" = "sha256-iskbqB2ebP+4iyRE4Ve5TgGXt9z12/Dpznhmwh0wrvI=";
    };
  };
  # Keep the dependency's own upstream lock provenance available to its
  # unchanged binding-version guard. The shared Codex lock has unrelated
  # Windows versions, so the guard's parent-directory fallback is ambiguous.
  mxcSource = pkgs.fetchgit {
    url = "https://github.com/microsoft/mxc";
    rev = "c66201839d63cae2239db5e92f1f1d6076cf5181";
    hash = "sha256-74e6KZTaErXycDIB5LxQduNvLhv1ULHlHmjmEW7sNmk=";
    fetchSubmodules = true;
  };
  cargoVendor = rustPlatform.importCargoLock cargoLock;
  cargoDeps = pkgs.runCommand "cargo-vendor-dir" {
    nativeBuildInputs = [ pkgs.python3 ];
  } ''
    python3 - ${./Cargo.lock} ${mxcSource}/src/Cargo.lock ${cargoVendor}/mxc-sdk-1.1.0/Cargo.toml <<'PY'
import sys, tomllib
from pathlib import Path
root, upstream, manifest = [tomllib.loads(Path(path).read_text()) for path in sys.argv[1:]]
mxc = [package for package in root["package"] if package["name"] == "mxc-sdk"]
assert len(mxc) == 1, "mxc dependency selection is ambiguous"
selected = [dep.split()[1] for dep in mxc[0]["dependencies"] if dep.startswith("windows ")]
assert len(selected) == 1, "mxc Windows dependency is not version-qualified"
windows = [package["version"] for package in upstream["package"] if package["name"] == "windows"]
assert windows == selected, "upstream mxc lock disagrees with the actual Codex dependency resolution"
requirements = {table["dependencies"]["windows"]["version"] for table in manifest["target"].values()
                if "windows" in table.get("dependencies", {})}
assert requirements == {".".join(selected[0].split(".")[:2])}, "mxc Windows manifest requirement disagrees"
PY
    mkdir -p "$out"
    cp -a ${cargoVendor}/. "$out/"
    chmod u+w "$out"
    rm "$out/mxc-sdk-1.1.0"
    cp -aL ${cargoVendor}/mxc-sdk-1.1.0 "$out/mxc-sdk-1.1.0"
    chmod u+w "$out/mxc-sdk-1.1.0"
    cp ${mxcSource}/src/Cargo.lock "$out/mxc-sdk-1.1.0/Cargo.lock"
  '';
  upstream = pkgs.callPackage (source + "/codex-rs") {
    inherit rustPlatform version;
  };
  native = upstream.overrideAttrs (old: {
    pname = "codex-web-search-json-core";
    patches = (old.patches or [ ]) ++ [ ./web-search-json.patch ];
    patchFlags = [ "-p2" ];
    postPatch = (old.postPatch or "") + ''
      cp ${./Cargo.lock} Cargo.lock
    '';
    # overrideAttrs runs after buildRustPackage has computed cargoDeps; replace
    # that derivation explicitly so the normalized lock and exact git hashes win.
    inherit cargoDeps;
    cargoBuildFlags = [ "-p" "codex-cli" "--bin" "codex" ];
    env = (old.env or { }) // {
      LIBCLANG_PATH = "${pkgs.llvmPackages.libclang.lib}/lib";
      CC = "${pkgs.llvmPackages.clang}/bin/clang";
      CXX = "${pkgs.llvmPackages.clang}/bin/clang++";
    };
  });
  provenance = {
    upstreamRevision = source.rev;
    upstreamVersion = version;
    acceptedSourceCommit = source.rev;
    patchScope = "web-search-jsonl-regression-only";
    patchSHA256 = builtins.hashFile "sha256" ./web-search-json.patch;
    normalizedLockSHA256 = builtins.hashFile "sha256" ./Cargo.lock;
    inherit rustVersion;
    executableTarget = pkgs.stdenv.hostPlatform.rust.rustcTarget;
    resourcesFromOfficialRelease = "rust-v${version}";
    officialBundle = toString officialCodex;
    mxcBindingLockSource = "${mxcSource}/src/Cargo.lock";
  };
in pkgs.runCommand "codex-${version}-web-search-json" {
  pname = "codex";
  inherit version;
  passthru = { inherit native provenance officialCodex; };
  meta.mainProgram = "codex";
} ''
  mkdir -p "$out"
  cp -a ${officialCodex}/. "$out/"
  chmod u+w "$out" "$out/bin"
  rm "$out/bin/codex"
  install -m 0755 ${native}/bin/codex "$out/bin/codex"
  ln -s ../codex-path/rg "$out/bin/rg"
  test -x "$out/bin/codex-code-mode-host"
  test -x "$out/bin/codex-exec-server"
  test -x "$out/bin/rg"
  test -x "$out/codex-resources/bwrap"
  test -d "$out/codex-resources/voice"
  "$out/bin/codex" --version | grep -Fx 'codex-cli ${version}'
  "$out/bin/codex" app-server --help | grep -F -- '--listen'
  mkdir -p "$out/share/codex-source"
  cp ${pkgs.writeText "codex-source.json" (builtins.toJSON provenance)} "$out/share/codex-source/source.json"
  sha256sum "$out/bin/codex" > "$out/share/codex-source/binary.sha256"
''
