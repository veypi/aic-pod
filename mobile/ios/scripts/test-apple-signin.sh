#!/usr/bin/env bash
#
# test-apple-signin.sh — Apple 原生登录取消/失败分类与双语 l10n key 回归
#
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
pod="$(cd "$root/../.." && pwd)"
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build_dir="$root/.build/AppleSignInTests"
module_cache="$build_dir/ModuleCache"
mkdir -p "$build_dir" "$module_cache"

xcrun --sdk macosx swiftc \
  -module-cache-path "$module_cache" \
  "$root/IvecAI/Features/Auth/AppleSignInSupport.swift" \
  "$root/Tests/AppleSignInTests.swift" \
  -o "$build_dir/AppleSignInTests"

"$build_dir/AppleSignInTests"

python3 - "$pod" <<'PY'
import json, sys
pod = sys.argv[1]
key = "error.apple_sign_in_failed"
with open(f"{pod}/client-bridge/l10n.json", encoding="utf-8") as f:
    src = json.load(f)
with open(f"{pod}/mobile/harmonyos/entry/src/main/resources/rawfile/l10n.json", encoding="utf-8") as f:
    hm = json.load(f)
assert src["zh-CN"][key] and src["en-US"][key], "missing bilingual apple error key"
assert src["zh-CN"] == hm["zh-CN"] and src["en-US"] == hm["en-US"], "HarmonyOS l10n copy out of sync"
print("l10n key parity passed")
PY
