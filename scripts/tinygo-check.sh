#!/usr/bin/env bash
# Verify tinybind runtimes and generated code under TinyGo.
# Project baseline: TinyGo 0.45.0 or newer.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if ! command -v tinygo >/dev/null; then
  echo "tinygo not installed" >&2
  exit 1
fi

echo "==> tinygo version"
tinygo version

TINYGO_VERSION="$(tinygo version | awk '{print $3}')"
GO_VERSION="$(go env GOVERSION)"
MIN_TINYGO_VERSION="0.45.0"
if [[ "$(printf '%s\n%s\n' "$MIN_TINYGO_VERSION" "$TINYGO_VERSION" | sort -V | head -n1)" != "$MIN_TINYGO_VERSION" ]]; then
  echo "expected TinyGo $MIN_TINYGO_VERSION or newer, got $TINYGO_VERSION" >&2
  exit 1
fi
if [[ "$GO_VERSION" != go1.27.* ]]; then
  echo "expected Go 1.27.x, got $GO_VERSION" >&2
  exit 1
fi
echo "validated toolchain: TinyGo $TINYGO_VERSION + $GO_VERSION"

echo "==> tinygo test (runtime + generated mapping)"
# mappingfixture also contains host-generator tests that shell out to the Go
# toolchain; they carry a !tinygo tag, because -run selects at run time and this
# binary still has to compile whatever the excluded tests import. They remain
# covered by go test.
tinygo test -run 'Test(Bind|Decode|Write|RoundTrip|GeneratedFile)' ./internal/mappingfixture
tinygo test ./internal/tinycheck ./httpbind
# jsonbind is the runtime every TinyGo binary carries, and its nesting bound is
# sized for TinyGo's stacks, so it runs on both schedulers: the wasm one is where
# an overflow shows up as a wrong answer rather than a crash.
tinygo test ./jsonbind
tinygo test -target=wasip1 ./jsonbind
# database/sql builds under the baseline TinyGo, so the SQL runtime is a target too.
tinygo test ./sqlbind
# The DynamoDB item codec. Only the codec tests build here: the ones beside them
# drive the driver over an httptest server, and TinyGo has no net/http server,
# so those carry a !tinygo tag.
tinygo test ./internal/dynamofixture
# htmlbind is a rendering runtime with no net/http dependency, so it is a TinyGo
# target like the rest. It is listed separately because its await and live
# boundaries are the only place the package starts goroutines and selects on a
# context, which is where a scheduler difference would show up first.
tinygo test ./htmlbind
# The same suite again on wasm, whose cooperative scheduler is the case that
# differs most from the native one. Tests needing recover return early there:
# TinyGo's wasm targets do not run deferred recover at all, so a panicking
# external ends the program instead of becoming an AsyncError. That is a platform
# limitation rather than a project one, and htmlbind.panicRecovery names it.
# They log rather than call t.Skip, because TinyGo implements neither SkipNow nor
# the runtime.Goexit it needs and reports a skipped test as a failure.
tinygo test -target=wasip1 ./htmlbind

echo "==> tinygo run smoke (Bind/Write via generated code)"
tinygo run ./testdata/cmd/tinygo-bind-smoke

echo "==> tinygo run smoke (live boundary rendering, native and wasm)"
# The unit tests cover the runtime in isolation; this renders a live boundary the
# way a handler does, on both schedulers, so the goroutine and pull-sequence path
# is exercised end to end rather than only under the test harness.
tinygo run ./testdata/cmd/tinygo-htmlbind-smoke
tinygo run -target=wasip1 ./testdata/cmd/tinygo-htmlbind-smoke

echo "==> tinygo build -target wasm (JSON-only generated code)"
JSON_DEPS="$(go list -deps ./testdata/cmd/tinygo-json-smoke)"
if grep -Eq '^(net/http|database/sql|github.com/shibukawa/tinybind-go/httpbind)$' <<<"$JSON_DEPS"; then
  echo "JSON-only dependency graph contains an HTTP or SQL runtime" >&2
  exit 1
fi
tinygo build -target wasm -o /tmp/tinybind-json-smoke.wasm ./testdata/cmd/tinygo-json-smoke

echo "==> tinygo build -target wasm and run -target wasip1 (TOML-only generated code)"
# tomlbind is the TOML layer on its own: the graph must carry none of the CLI,
# env or config-dir parsers configbind links, and no HTTP or SQL runtime.
TOML_DEPS="$(go list -deps ./testdata/cmd/tinygo-toml-smoke)"
if grep -Eq '^(net/http|database/sql|github.com/shibukawa/tinybind-go/httpbind|github.com/shibukawa/tinybind-go/configbind|github.com/shibukawa/tinybind-go/cliparser|github.com/shibukawa/configdir|github.com/hashicorp/go-envparse)$' <<<"$TOML_DEPS"; then
  echo "TOML-only dependency graph contains a config, HTTP, or SQL runtime" >&2
  exit 1
fi
tinygo build -target wasm -o /tmp/tinybind-toml-smoke.wasm ./testdata/cmd/tinygo-toml-smoke
tinygo run -target=wasip1 ./testdata/cmd/tinygo-toml-smoke

# The CBOR game-codec smoke is gone with the pass that generated it: the wire
# and world profiles are ebigentserver's protocol, and their codecs are
# generated application-side since decision:cbor-codecs-are-application-side.
# The application/cbor HTTP negotiation that stayed here is covered by go test
# (generator and root cbor tests); it has no committed TinyGo fixture to smoke.

echo "OK: TinyGo checks passed"
