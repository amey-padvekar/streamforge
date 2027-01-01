#!/bin/sh
# Builds apps/mac/build/StreamForge.app for this Mac's processor.
#
# To give the app to others, sign and notarize it, which needs a paid Apple Developer account:
#   SIGN_IDENTITY="Developer ID Application: ..." NOTARY_PROFILE=<profile> apps/mac/build.sh
# Make the profile once with: xcrun notarytool store-credentials <profile>
set -eu
cd "$(dirname "$0")"

AGENT=${AGENT:-../../agent-rs/target/release/streamforge-agent}
if [ "$AGENT" = ../../agent-rs/target/release/streamforge-agent ]; then
  cargo build --release --manifest-path ../../agent-rs/Cargo.toml
fi
swift build -c release

APP=build/StreamForge.app
rm -rf build
mkdir -p $APP/Contents/MacOS $APP/Contents/Resources
cp Info.plist $APP/Contents/
cp .build/release/StreamForge "$AGENT" $APP/Contents/MacOS/
swift icon.swift build/AppIcon.iconset
iconutil -c icns build/AppIcon.iconset -o $APP/Contents/Resources/AppIcon.icns

# "-" signs for this Mac only. macOS then asks for the permissions again after every build.
IDENTITY=${SIGN_IDENTITY:--}
for item in $APP/Contents/MacOS/streamforge-agent $APP; do
  if [ "$IDENTITY" = - ]; then
    codesign --force --sign - "$item"
  else
    codesign --force --options runtime --timestamp --sign "$IDENTITY" "$item"
  fi
done
codesign --verify --deep --strict $APP

if [ -n "${NOTARY_PROFILE:-}" ]; then
  ditto -c -k --keepParent $APP build/StreamForge.zip
  xcrun notarytool submit build/StreamForge.zip --keychain-profile "$NOTARY_PROFILE" --wait
  xcrun stapler staple $APP
  ditto -c -k --keepParent $APP build/StreamForge.zip # Again, now with the ticket.
fi
echo "Built apps/mac/$APP"
