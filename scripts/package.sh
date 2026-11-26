#!/usr/bin/env bash
# Builds the plugin for every supported platform and packages each one as a zip
# whose manifest.json carries the version and the checksum of the binary beside
# it. The host verifies that checksum at install time, so a manifest written by
# hand will not do.
set -euo pipefail

cd "$(dirname "$0")/.."

# The manifest is the plugin's identity: the version it declares is the one
# that gets packaged and released, so the tag and the manifest cannot drift
# apart silently. An explicit VERSION still wins, for CI.
version="${VERSION:-}"
if [ -z "$version" ]; then
	version="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' manifest.json)"
fi
version="${version:-0.1.0}"
platforms="${PLATFORMS:-linux/amd64 linux/arm64 darwin/arm64}"
out="dist"
name="silo-plugin-link-previews"

rm -rf "$out"
mkdir -p "$out"
# One line per platform binary, in the sha256sum format a catalog reads.
: > "$out/checksums.txt"

for platform in $platforms; do
	os="${platform%%/*}"
	arch="${platform##*/}"
	stage="$out/$name-$os-$arch"
	mkdir -p "$stage"

	GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 \
		go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/plugin" .

	checksum="$(sha256sum "$stage/plugin" | cut -d' ' -f1)"
	sed -e "s/\"checksum\": *\"[0-9a-f]*\"/\"checksum\": \"$checksum\"/" \
	    -e "s/\"version\": *\"[^\"]*\"/\"version\": \"$version\"/" \
	    manifest.json > "$stage/manifest.json"

	# The manifest in the archive must describe the binary beside it. The
	# binary is not run here: most of these are cross-compiled and cannot
	# execute on the machine that built them.
	shipped="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["checksum"])' "$stage/manifest.json")"
	if [ "$shipped" != "$checksum" ]; then
		echo "checksum mismatch for $platform: manifest $shipped, binary $checksum" >&2
		exit 1
	fi

	# python3 rather than the zip tool: this has to run on hosts without one.
	ZIP_NAME="${name}_${version}_${os}_${arch}.zip" python3 - "$stage" "$out" <<-'PY'
	import os, sys, zipfile
	stage, out = sys.argv[1], sys.argv[2]
	target = os.path.join(out, os.environ["ZIP_NAME"])
	with zipfile.ZipFile(target, "w", zipfile.ZIP_DEFLATED) as archive:
	    for entry in ("plugin", "manifest.json"):
	        archive.write(os.path.join(stage, entry), entry)
	PY
	cp "$stage/plugin" "$out/plugin-$os-$arch"
	printf '%s  %s\n' "$checksum" "plugin-$os-$arch" >> "$out/checksums.txt"
	rm -rf "$stage"
	echo "packaged ${name}_${version}_${os}_${arch}.zip"
done
