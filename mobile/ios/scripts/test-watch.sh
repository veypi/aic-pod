#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/WatchTests"
module_cache="$build_dir/ModuleCache"
mkdir -p "$build_dir" "$module_cache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/Shared/WatchContract.swift" \
  "$root/Tests/WatchContractTests.swift" \
  -o "$build_dir/WatchContractTests"
"$build_dir/WatchContractTests"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Features/Watch/WatchRealtimeStore.swift" \
  "$root/Tests/WatchRealtimeStoreTests.swift" \
  -o "$build_dir/WatchRealtimeStoreTests"
"$build_dir/WatchRealtimeStoreTests"
