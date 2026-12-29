#!/usr/bin/env bash
# 独立编译并运行 MobileHostEnsureClient 的 Ensure/Issue 与本地复用回归测试。
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/MobileHostEnsureTests"
mkdir -p "$build_dir/ModuleCache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$build_dir/ModuleCache" \
  "$root/IvecAI/Features/MobileHost/MobileHostSupport.swift" \
  "$root/IvecAI/Features/MobileHost/MobileHostEnsureClient.swift" \
  "$root/IvecAI/Shared/ServerOrigin.swift" \
  "$root/IvecAI/Shared/AicLog.swift" \
  "$root/IvecAI/Shared/KeychainStore.swift" \
  "$root/Tests/MobileHostEnsureTests.swift" \
  -o "$build_dir/MobileHostEnsureTests"

"$build_dir/MobileHostEnsureTests"
