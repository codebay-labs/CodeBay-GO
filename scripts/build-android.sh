#!/usr/bin/env bash
# Build an installable Android package without changing the local SDK.
# Pass --release to build a release-signed APK; it requires the
# ANDROID_KEYSTORE_FILE / ANDROID_KEYSTORE_PASSWORD / ANDROID_KEY_ALIAS /
# ANDROID_KEY_PASSWORD environment variables.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../android"
export ANDROID_HOME="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
if [[ -z "${JAVA_HOME:-}" && -d "/Applications/Android Studio.app/Contents/jbr/Contents/Home" ]]; then
  export JAVA_HOME="/Applications/Android Studio.app/Contents/jbr/Contents/Home"
fi
build_type="debug"
task="assembleDebug"
if [[ "${1:-}" == "--release" ]]; then
  shift
  build_type="release"
  task="assembleRelease"
  for var in ANDROID_KEYSTORE_FILE ANDROID_KEYSTORE_PASSWORD ANDROID_KEY_ALIAS ANDROID_KEY_PASSWORD; do
    if [[ -z "${!var:-}" ]]; then
      echo "error: --release requires $var" >&2
      exit 1
    fi
  done
fi
./gradlew "$task" "$@"
mkdir -p ../build/android
cp "build/outputs/apk/${build_type}/CodeBay-${build_type}.apk" ../build/android/CodeBay.apk
ls -lh ../build/android/CodeBay.apk
