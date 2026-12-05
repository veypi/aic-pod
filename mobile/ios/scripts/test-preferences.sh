#!/usr/bin/env bash
#
# test-preferences.sh — 设备偏好（主题 / 语言）回归
#
# 覆盖：值域白名单、no-op 语义、设备级持久化、桥快照注入、事件同步。
# 独立编译运行，不依赖 Xcode 工程。
#
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/PreferenceTests"
module_cache="$build_dir/ModuleCache"
mkdir -p "$build_dir" "$module_cache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Shared/Preferences.swift" \
  "$root/IvecAI/Shared/BridgeError.swift" \
  "$root/IvecAI/Shared/PreferenceStore.swift" \
  "$root/IvecAI/Shared/PreferenceHub.swift" \
  "$root/IvecAI/Shared/AicHostBridge.swift" \
  "$root/IvecAI/Shared/ServerOrigin.swift" \
  "$root/IvecAI/Shared/AicLog.swift" \
  "$root/Tests/PreferencesTests.swift" \
  -o "$build_dir/PreferencesTests"

"$build_dir/PreferencesTests"
