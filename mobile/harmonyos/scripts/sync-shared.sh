#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
POD="$(cd "${ROOT}/../.." && pwd)"
MEDIA="${ROOT}/entry/src/main/resources/base/media"
RAWFILE="${ROOT}/entry/src/main/resources/rawfile"
APP_MEDIA="${ROOT}/AppScope/resources/base/media"

mkdir -p "${MEDIA}" "${RAWFILE}" "${APP_MEDIA}"
cp "${POD}/client-bridge/l10n.json" "${RAWFILE}/l10n.json"
cp "${POD}/mobile/ios/IvecAI/Resources/Assets.xcassets/BrandLogo.imageset/brand-logo.svg" "${MEDIA}/brand_logo.svg"
cp "${POD}/mobile/ios/IvecAI/Resources/Assets.xcassets/AppIcon.appiconset/ivec-app-icon-1024.png" "${MEDIA}/app_icon.png"
cp "${POD}/mobile/ios/IvecAI/Resources/Assets.xcassets/AppIcon.appiconset/ivec-app-icon-1024.png" "${APP_MEDIA}/app_icon.png"
