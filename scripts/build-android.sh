#!/usr/bin/env bash
# Build the CodeBay Chat Android App with MyGo.
#
# Uses cmd/android/android.mod so the app builds against the verified MyGo
# beta.17 module without touching the desktop module's go.mod. The script
# only checks the local Android toolchain; it never installs SDK packages,
# accepts licenses, or modifies global settings.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APP_DIR="$ROOT/cmd/android"
MODFILE="$APP_DIR/android.mod"

if [[ ! -f "$MODFILE" ]]; then
  echo "error: missing $MODFILE" >&2
  exit 1
fi

export GOTOOLCHAIN=auto
export GOFLAGS="-modfile=$MODFILE"

# --- Android toolchain check ------------------------------------------------

SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
if [[ ! -d "$SDK/platforms" ]]; then
  echo "error: Android SDK not found (looked in: $SDK)" >&2
  echo "hint: install Android SDK Platform 36 and build-tools via Android Studio," >&2
  echo "      or set ANDROID_HOME to an existing SDK." >&2
  exit 2
fi

NDK="${ANDROID_NDK_HOME:-}"
if [[ -z "$NDK" && -d "$SDK/ndk" ]]; then
  NDK="$(find "$SDK/ndk" -mindepth 1 -maxdepth 1 -type d | sort | tail -n 1)"
fi
if [[ -z "$NDK" || ! -d "$NDK/toolchains/llvm/prebuilt" ]]; then
  echo "error: Android NDK not found." >&2
  echo "hint: install 'NDK (Side by side)' in Android Studio's SDK Manager, or set" >&2
  echo "      ANDROID_NDK_HOME to an existing NDK directory, then rerun this script." >&2
  echo "      This script does not install packages or accept licenses for you." >&2
  exit 3
fi

JAVA_BIN="${JAVA_HOME:+$JAVA_HOME/bin/}java"
if ! command -v "$JAVA_BIN" >/dev/null 2>&1; then
  echo "error: Java 17 not found (set JAVA_HOME or install Android Studio)." >&2
  exit 4
fi

echo "SDK:   $SDK"
echo "NDK:   $NDK"
echo "MyGo:  $(cd "$APP_DIR" && go list -m github.com/egoist/mygo)"

# --- build ------------------------------------------------------------------

cd "$APP_DIR"
go tool mygo build -platform android/arm64 "$@"

OUT="$APP_DIR/dist/android"
if [[ -d "$OUT" ]]; then
  echo "APK:"
  ls -lh "$OUT"/*.apk 2>/dev/null || true
fi
