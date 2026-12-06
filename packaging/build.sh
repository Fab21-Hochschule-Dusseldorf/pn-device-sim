#!/bin/sh
# Builds the installers into dist/: for macOS a .pkg with a universal app (Apple silicon and
# Intel), for Windows a setup program each for x64 and arm64. Needs macOS with Xcode's command
# line tools, Go and NSIS (makensis), e.g. nix shell nixpkgs#go nixpkgs#nsis -c packaging/build.sh
set -eu
cd "$(dirname "$0")/.."
VERSION=${VERSION:-0.2.1}
work=dist/work
rm -rf dist && mkdir -p "$work"
ld="-s -w -X main.trayDefault=1 -X main.release=$VERSION"

# the notice the installers show first, with the license
{ cat packaging/notice.txt; cat LICENSE; } > "$work/notice.txt"

# macOS
root="$work/mac/root"
app="$root/Applications/pn-device-sim.app/Contents"
sup="$root/Library/Application Support/pn-device-sim"
mkdir -p "$app/MacOS" "$app/Resources" "$sup" "$root/Library/LaunchDaemons"
for a in arm64 amd64; do
	arch=$a; [ $a = amd64 ] && arch=x86_64
	CGO_ENABLED=1 GOOS=darwin GOARCH=$a CC="/usr/bin/clang -arch $arch" MACOSX_DEPLOYMENT_TARGET=11.0 \
		go build -trimpath -ldflags "$ld" -o "$work/mac/pn-device-sim-$a" .
done
lipo -create -output "$app/MacOS/pn-device-sim" "$work/mac/pn-device-sim-arm64" "$work/mac/pn-device-sim-amd64"
sed "s/@VERSION@/$VERSION/" packaging/macos/Info.plist > "$app/Info.plist"
cp packaging/icons/app.icns "$app/Resources/"
cp "$work/notice.txt" "$app/Resources/"
cp -R LICENSES "$app/Resources/"
xattr -cr "$root" 2>/dev/null || true # (no extended attributes: codesign refuses them, pkgbuild would ship them as ._ files)
codesign --force --deep -s - "$root/Applications/pn-device-sim.app" # (ad hoc: not notarized)
cp packaging/macos/bpf.sh packaging/macos/uninstall.sh "$sup/"
cp packaging/macos/io.github.fab21-hochschule-dusseldorf.pn-device-sim.bpf.plist "$root/Library/LaunchDaemons/"
pkgbuild --analyze --root "$root" "$work/mac/components.plist" >/dev/null
plutil -replace 0.BundleIsRelocatable -bool NO "$work/mac/components.plist"
COPYFILE_DISABLE=1 pkgbuild --root "$root" --component-plist "$work/mac/components.plist" --scripts packaging/macos/scripts \
	--identifier io.github.fab21-hochschule-dusseldorf.pn-device-sim --version "$VERSION" \
	--install-location / "$work/mac/pn-device-sim.pkg" >/dev/null
mkdir -p "$work/mac/resources" && cp "$work/notice.txt" "$work/mac/resources/"
sed "s/@VERSION@/$VERSION/" packaging/macos/distribution.xml > "$work/mac/distribution.xml"
productbuild --distribution "$work/mac/distribution.xml" --resources "$work/mac/resources" \
	--package-path "$work/mac" "dist/pn-device-sim-$VERSION-macos.pkg" >/dev/null

# Windows
for p in amd64:x64 arm64:arm64; do
	goarch=${p%%:*} arch=${p##*:}
	src="$work/win-$arch"
	mkdir -p "$src"
	GOOS=windows GOARCH=$goarch go build -trimpath -ldflags "$ld -H=windowsgui" -o "$src/pn-device-sim.exe" .
	cp packaging/icons/app.ico "$work/notice.txt" "$src/"
	cp -R LICENSES "$src/"
	makensis -V2 -DVERSION="$VERSION" -DARCH="$arch" -DSRC="$PWD/$src" -DOUT="$PWD/dist/pn-device-sim-$VERSION-windows-$arch-setup.exe" packaging/windows/installer.nsi
done
rm -rf "$work"
ls -l dist
