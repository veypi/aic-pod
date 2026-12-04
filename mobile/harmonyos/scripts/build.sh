#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DEVECO_HOME="${DEVECO_HOME:-/Applications/DevEco-Studio.app/Contents}"
export DEVECO_HOME
export DEVECO_SDK_HOME="${DEVECO_SDK_HOME:-${DEVECO_HOME}/sdk}"
export JAVA_HOME="${JAVA_HOME:-${DEVECO_HOME}/jbr/Contents/Home}"
export PATH="${JAVA_HOME}/bin:${DEVECO_HOME}/tools/node/bin:${DEVECO_HOME}/tools/hvigor/bin:${DEVECO_HOME}/tools/ohpm/bin:${PATH}"

# hvigor 依赖的 @ohos/hvigor-ohos-plugin 只发布在华为 npm 仓库，
# npmjs / npmmirror / ohpm.openharmony.cn 上均无此包，未指定时安装会 404。
# bash 不允许 export 带 @ / : 的变量名，只能用 env 前缀传入。
NPM_REGISTRY="${NPM_REGISTRY:-https://registry.npmmirror.com}"
OHOS_NPM_REGISTRY="${OHOS_NPM_REGISTRY:-https://repo.harmonyos.com/npm/}"
MODE="${1:-debug}"

bash "${ROOT}/scripts/sync-shared.sh"
cd "${ROOT}"
env \
  npm_config_registry="${NPM_REGISTRY}" \
  'npm_config_@ohos:registry='"${OHOS_NPM_REGISTRY}" \
  node "${DEVECO_HOME}/tools/hvigor/bin/hvigorw.js" \
  --mode module \
  -p product=default \
  -p module=entry@default \
  -p "buildMode=${MODE}" \
  assembleHap \
  --no-daemon
