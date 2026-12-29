#!/usr/bin/env bash
# Build and run pure-C host unit tests on macOS/Linux without ESP-IDF (plain + ASan/UBSan passes).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${HERE}/.." && pwd)"
OUT="${TMPDIR:-/tmp}/aic_core_test"
CC="${CC:-cc}"

"${CC}" -std=c11 -Wall -Wextra -Werror -O2 \
  -I"${ROOT}/components/aic_core/include" \
  -I"${HERE}" \
  "${ROOT}"/components/aic_core/src/*.c \
  "${HERE}/test_core.c" \
  -o "${OUT}"
"${OUT}"

if "${CC}" -fsanitize=address,undefined -x c - -o "${TMPDIR:-/tmp}/aic_san_probe" <<< 'int main(void){return 0;}' 2>/dev/null; then
  SAN_OUT="${TMPDIR:-/tmp}/aic_core_test_san"
  "${CC}" -std=c11 -Wall -Wextra -Werror -O1 -g -fsanitize=address,undefined -fno-omit-frame-pointer \
    -I"${ROOT}/components/aic_core/include" \
    -I"${HERE}" \
    "${ROOT}"/components/aic_core/src/*.c \
    "${HERE}/test_core.c" \
    -o "${SAN_OUT}"
  "${SAN_OUT}"
  echo "ALL SANITIZER TESTS PASSED"
fi
