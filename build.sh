#!/bin/sh
# Builds dist/Extirpate.app for Apple silicon, on macOS or Linux.
# Needs Go. Signs with codesign on macOS, or rcodesign elsewhere.
set -eu
cd "$(dirname "$0")"
app=dist/Extirpate.app
rm -rf dist
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/Licenses"
CGO_ENABLED=0 GOOS=darwin GOARCH=${TEST_ARCH:-arm64} go build -trimpath -ldflags="-s -w" -o "$app/Contents/MacOS/extirpate" .
cp packaging/Info.plist "$app/Contents/Info.plist"
cp packaging/icon.icns "$app/Contents/Resources/AppIcon.icns"
for m in github.com/ebitengine/purego howett.net/plist; do
  install -m 644 "$(go list -m -f '{{.Dir}}' "$m")/LICENSE" "$app/Contents/Resources/Licenses/$(basename "$m").txt"
done
if command -v codesign >/dev/null; then
  codesign --force --sign - "$app"
else
  "${RCODESIGN:-rcodesign}" sign "$app"
fi
(cd dist && zip -qry Extirpate.zip Extirpate.app)
echo "Built $app"
