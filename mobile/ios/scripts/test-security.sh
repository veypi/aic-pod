#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/SecurityTests"
module_cache="$build_dir/ModuleCache"
mkdir -p "$build_dir" "$module_cache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Shared/ServerOrigin.swift" \
  "$root/IvecAI/Shared/ServerHistory.swift" \
  "$root/IvecAI/Shared/AuthModels.swift" \
  "$root/IvecAI/Shared/AuthRequest.swift" \
  "$root/Tests/ServerOriginTests.swift" \
  -o "$build_dir/ServerOriginTests"

"$build_dir/ServerOriginTests"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Shared/PageStorage.swift" \
  "$root/Tests/PageStorageTests.swift" \
  -o "$build_dir/PageStorageTests"

"$build_dir/PageStorageTests"
