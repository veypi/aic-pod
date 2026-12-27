#!/usr/bin/env bash
#
# test-mobile-host.sh — 移动端 JS Host 原生桥纯逻辑回归
#
# 覆盖：逻辑路径防 `..`/NUL/空段逃逸、composite 凭证解析与 AuthToken 截取、
# 回包 JSON 注入安全序列化、受管文件 fs_* 原语与符号链接逃逸拦截。
# 独立编译运行（macOS swiftc），不依赖 Xcode 工程与模拟器。
#
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/MobileHostTests"
module_cache="$build_dir/ModuleCache"
mkdir -p "$build_dir" "$module_cache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Features/MobileHost/MobileHostSupport.swift" \
  "$root/IvecAI/Features/MobileHost/MobileHostFileStore.swift" \
  "$root/Tests/MobileHostTests.swift" \
  -o "$build_dir/MobileHostTests"

"$build_dir/MobileHostTests"
