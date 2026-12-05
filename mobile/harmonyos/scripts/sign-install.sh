#!/bin/bash
# 调试包构建 + 手动签名 + 安装（绕开 DevEco 自动签名）。
# 背景：DevEco 自动签名会把 Profile 关联到错误的 AGC 应用（appIdentifier=6918749487764430323），
# 且 Run 会覆盖手动安装的包。华为账号登录要求 appIdentifier=6917620993145745936。
# 材料：signing/harmonyos/{app-release.p12,debug-ivec.cer,debug-ivec.p7b}
#   - app-release.p12：与上架备案同一把私钥（口令见 signing/PASSWORDS.md）
#   - debug-ivec.cer：用 app-release.csr 在 AGC 申请的调试证书链（叶子+中间CA+根CA）
#   - debug-ivec.p7b：AGC「调试」Profile（应用 ivec ai + 该调试证书 + 已注册设备）
# 换签名身份后安装若报 9568332 sign info inconsistent，需先卸载：hdc uninstall com.ivec.ai
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SIGNING="${ROOT}/../../signing/harmonyos"
DEVECO_HOME="${DEVECO_HOME:-/Applications/DevEco-Studio.app/Contents}"
JAVA="${DEVECO_HOME}/jbr/Contents/Home/bin/java"
HDC="${DEVECO_HOME}/sdk/default/openharmony/toolchains/hdc"
SIGN_TOOL="${DEVECO_HOME}/sdk/default/openharmony/toolchains/lib/hap-sign-tool.jar"
STORE_PWD="CdX1qETuSJNbhSM3Luy2HQs2"
DEVICE="${HDC_DEVICE:-6MFBB25A31201964}"
OUT="${ROOT}/entry/build/default/outputs/default"

bash "${ROOT}/scripts/build.sh" release
"${JAVA}" -jar "${SIGN_TOOL}" sign-app \
  -keyAlias "ivec AI" -signAlg SHA256withECDSA -mode localSign \
  -appCertFile "${SIGNING}/debug-ivec.cer" \
  -profileFile "${SIGNING}/debug-ivec.p7b" \
  -inFile "${OUT}/entry-default-unsigned.hap" \
  -keystoreFile "${SIGNING}/app-release.p12" \
  -outFile "${OUT}/entry-default-signed.hap" \
  -keyPwd "${STORE_PWD}" -keystorePwd "${STORE_PWD}"

"${HDC}" -t "${DEVICE}" install "${OUT}/entry-default-signed.hap"
"${HDC}" -t "${DEVICE}" shell bm dump -n com.ivec.ai | grep -E '"appIdentifier"|"appProvisionType"' | head -2
