#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# 纯逻辑模块（shared/Preferences.ets、bridge/BridgeScript.ets）用 node 的类型擦除直接跑真实源码。
node --test "${ROOT}"/tests/*.test.mjs
