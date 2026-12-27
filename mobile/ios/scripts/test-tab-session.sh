#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/TabSessionTests"
module_cache="$build_dir/ModuleCache"
mkdir -p "$build_dir" "$module_cache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Shared/Preferences.swift" \
  "$root/IvecAI/Shared/BridgeError.swift" \
  "$root/IvecAI/Shared/TabSession.swift" \
  "$root/IvecAI/Shared/AicHostBridge.swift" \
  "$root/IvecAI/Shared/ServerOrigin.swift" \
  "$root/IvecAI/Shared/AicLog.swift" \
  "$root/Tests/TabSessionTests.swift" \
  -o "$build_dir/TabSessionTests"

"$build_dir/TabSessionTests"
