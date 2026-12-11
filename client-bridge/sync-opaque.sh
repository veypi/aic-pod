#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="${VBASE_UI:-${ROOT}/../vbase/ui/assets}"
FILES=(opaque.wasm wasm_exec.js opaque-bridge.js opaque-bridge.html)
TARGETS=(
  "${ROOT}/client-bridge/opaque"
  "${ROOT}/desktop/opaque"
  "${ROOT}/mobile/ios/IvecAI/Resources/Opaque"
  "${ROOT}/mobile/harmonyos/entry/src/main/resources/rawfile/opaque"
  "${ROOT}/mobile/android/app/src/main/assets/opaque"
)

for name in "${FILES[@]}"; do
  if [[ ! -f "${SRC}/${name}" ]]; then
    echo "missing OPAQUE source: ${SRC}/${name}" >&2
    exit 1
  fi
done
for target in "${TARGETS[@]}"; do
  mkdir -p "${target}"
  for name in "${FILES[@]}"; do
    cp "${SRC}/${name}" "${target}/${name}"
    cmp "${SRC}/${name}" "${target}/${name}"
  done
done
