#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/NearbyTests"
mkdir -p "$build_dir/ModuleCache"
xcrun --sdk macosx swiftc \
  -module-cache-path "$build_dir/ModuleCache" \
  "$root/IvecAI/Features/Nearby/NearbyFraming.swift" \
  "$root/IvecAI/Features/Nearby/NearbyConfigurationService.swift" \
  "$root/IvecAI/Shared/ServerOrigin.swift" \
  "$root/Tests/NearbyTests.swift" \
  -o "$build_dir/NearbyTests"
"$build_dir/NearbyTests"
