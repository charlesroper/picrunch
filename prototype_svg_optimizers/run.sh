#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PROTO_DIR="$ROOT/prototype_svg_optimizers"
WORK="${PROTO_WORK:-$(mktemp -d /tmp/proto-svg-run.XXXXXX)}"
mkdir -p "$WORK/bin" "$WORK/out"

# Locate oxvg
OXVG_BIN="${OXVG_BIN:-}"
if [[ -z "$OXVG_BIN" ]]; then
  for cand in "$WORK/bin/oxvg-aarch64-unknown-linux-gnu" "$WORK/bin/oxvg-aarch64-unknown-linux-musl" "$(command -v oxvg || true)"; do
    if [[ -n "$cand" && -x "$cand" ]]; then
      OXVG_BIN="$cand"
      break
    fi
  done
fi
if [[ -z "$OXVG_BIN" ]]; then
  echo "missing oxvg binary; set OXVG_BIN or place it in \$PROTO_WORK/bin" >&2
  exit 1
fi

# Locate or build svgm.wasm
SVGM_WASM="${SVGM_WASM:-$WORK/bin/svgm.wasm}"
SVGM_OPT_WASM="${SVGM_OPT_WASM:-$WORK/bin/svgm.opt.wasm}"
if [[ ! -f "$SVGM_WASM" ]]; then
  CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS="-C target-feature=+simd128 -C link-arg=-zstack-size=8388608" \
  CARGO_PROFILE_RELEASE_LTO=fat \
  CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1 \
  cargo build --release --target wasm32-wasip1 --manifest-path "$PROTO_DIR/svgm-wasi/Cargo.toml"
  cp "$PROTO_DIR/svgm-wasi/target/wasm32-wasip1/release/svgm-wasi.wasm" "$SVGM_WASM"
  if command -v wasm-opt >/dev/null 2>&1; then
    wasm-opt -Oz --enable-simd --enable-bulk-memory --enable-nontrapping-float-to-int --enable-sign-ext --enable-mutable-globals --enable-reference-types "$SVGM_WASM" -o "$SVGM_OPT_WASM"
  fi
fi

cd "$ROOT"
echo "=== wasm.go smoke test ==="
PROTO_SVGM_WASM="$SVGM_WASM" go test -tags=prototype -v -run TestPrototypeWasmGoSmoke .

echo "=== harness run ==="
OPT_ARG=()
if [[ -f "$SVGM_OPT_WASM" ]]; then
  OPT_ARG=(-wasm-opt "$SVGM_OPT_WASM")
fi
go run ./prototype_svg_optimizers/harness \
  -corpus "$PROTO_DIR/corpus" \
  -wasm "$SVGM_WASM" \
  "${OPT_ARG[@]}" \
  -oxvg "$OXVG_BIN" \
  -svgo "$(command -v svgo)" \
  -out "$PROTO_DIR/results.json" \
  -work "$WORK/out"
