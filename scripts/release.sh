#!/bin/sh
# Builds a release of Aether for Macs with Apple or Intel chips: one archive
# holding aether and aetherd, each a universal binary, and its SHA-256, in
# dist/. It publishes nothing.
#
#   scripts/release.sh 0.4.0
set -eu
cd "$(dirname "$0")/.."

version=${1:-}
case "$version" in
    [0-9]*.[0-9]*.[0-9]*) ;;
    *)
        echo "usage: scripts/release.sh VERSION, such as 0.4.0" >&2
        exit 2
        ;;
esac
if [ -n "$(git status --porcelain)" ] && [ -z "${AETHER_RELEASE_DIRTY:-}" ]; then
    echo "Commit first: a release is built from what is committed." >&2
    exit 1
fi

name="aether-$version"
rm -rf "dist/$name" dist/arm64 dist/amd64
mkdir -p "dist/$name/bin"
for arch in arm64 amd64; do
    # No C: the database driver is pure Go, so one build runs on every Mac.
    GOOS=darwin GOARCH=$arch CGO_ENABLED=0 go build -trimpath \
        -ldflags "-s -w -X aether/internal/config.Stamp=$version" \
        -o "dist/$arch/" ./cmd/aether ./cmd/aetherd
done
for program in aether aetherd; do
    lipo -create -output "dist/$name/bin/$program" "dist/arm64/$program" "dist/amd64/$program"
done
rm -rf dist/arm64 dist/amd64
cp README.md LICENSE "dist/$name/"

# The programs say the version they were given.
"dist/$name/bin/aether" version | grep -qx "aether $version"
"dist/$name/bin/aetherd" -version | grep -qx "aetherd $version"

tar -C dist -czf "dist/$name-macos.tar.gz" "$name"
(cd dist && shasum -a 256 "$name-macos.tar.gz" > "$name-macos.tar.gz.sha256")
echo "Built dist/$name-macos.tar.gz"
cat "dist/$name-macos.tar.gz.sha256"
echo "Not signed or notarized: macOS may ask before opening it. Homebrew builds from source instead."
