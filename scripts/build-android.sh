#!/usr/bin/env bash
# Build an installable Android package without changing the local SDK.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../android"
export ANDROID_HOME="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
if [[ -z "${JAVA_HOME:-}" && -d "/Applications/Android Studio.app/Contents/jbr/Contents/Home" ]]; then
  export JAVA_HOME="/Applications/Android Studio.app/Contents/jbr/Contents/Home"
fi
./gradlew assembleDebug "$@"
mkdir -p ../build/android
cp build/outputs/apk/debug/CodeBayChat-debug.apk ../build/android/CodeBay-Chat.apk
ls -lh ../build/android/CodeBay-Chat.apk
