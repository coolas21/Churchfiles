#!/bin/bash
# Builds "WING Auto-Mixer.app" for Apple and Intel Macs. Run on a Mac with Go installed.
set -euo pipefail
cd "$(dirname "$0")"
app="dist/WING Auto-Mixer.app"
rm -rf dist
mkdir -p "$app/Contents/MacOS"
for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/$arch" .
done
lipo -create dist/arm64 dist/amd64 -output "$app/Contents/MacOS/automixer"
rm dist/arm64 dist/amd64
cat > "$app/Contents/Info.plist" <<'P'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>automixer</string>
<key>CFBundleIdentifier</key><string>church.tech.wing-automixer</string>
<key>CFBundleName</key><string>WING Auto-Mixer</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>0.1</string>
<key>CFBundleVersion</key><string>1</string>
<key>LSMinimumSystemVersion</key><string>12.0</string>
<key>LSUIElement</key><true/>
<key>NSLocalNetworkUsageDescription</key><string>Needed to talk to the WING mixer and the VENU360.</string>
</dict></plist>
P
codesign --force --sign - "$app"
codesign --verify --strict "$app"
ditto -c -k --keepParent "$app" "dist/WING-Auto-Mixer.zip"
