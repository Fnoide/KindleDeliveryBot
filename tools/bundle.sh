#!/bin/sh
# Run from the project root on Linux x86_64 with Go, rustup, curl and unzip.
set -eu
export CGO_ENABLED=0
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pkg="$work/KindleDeliveryBot"
bin="$pkg/bin"
mkdir -p "$bin" dist
go build -trimpath -ldflags="-s -w" -o "$work/check" .
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$bin/kindlebot" .
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$bin/kindlemt" ./cmd/kindlemt
go run ./tools/buildcomic linux/arm64 "$bin"
curl --fail -LsS --retry 3 https://github.com/rupor-github/fb2cng/releases/download/v2.1.2/fbc-linux-arm64.zip -o "$work/fbc.zip"
echo "c777aa12b9592ea319d78b5ca6e979d9fad741169d088aa31dcacb3377189b8b  $work/fbc.zip" | sha256sum -c -
unzip -p "$work/fbc.zip" fbc > "$bin/fbc"
rustup target add aarch64-unknown-linux-musl
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld CARGO_PROFILE_RELEASE_LTO=false \
 cargo install boko --locked --version 0.6.0 --target aarch64-unknown-linux-musl --root "$work/boko"
cp "$work/boko/bin/boko" "$bin/"
cp "$HOME"/.cargo/registry/src/*/boko-0.6.0/LICENSE "$bin/LICENSE-GPL-3.0"
chmod 755 "$bin/kindlemt" "$bin/kindlebot" "$bin/go-comic-converter" "$bin/boko" "$bin/fbc"
cp -R openwrt converter licenses install.sh README.md THIRD_PARTY.md config.example.json "$pkg/"
# Include module notices for the separately linked MTProto client.
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/kindlemt | sort -u > "$work/mt-modules"
mkdir "$pkg/licenses/mtproto"
while read -r module dir; do
    [ -n "$module" ] || continue
    label=$(printf '%s' "$module" | tr / _)
    for notice in LICENSE LICENSE.txt LICENSE.md NOTICE COPYING; do
        if [ -f "$dir/$notice" ]; then
            cp "$dir/$notice" "$pkg/licenses/mtproto/$label-$notice"
        fi
    done
done < "$work/mt-modules"
test -s "$pkg/licenses/mtproto/github.com_gotd_td-LICENSE"
test -s "$pkg/licenses/mtproto/rsc.io_qr-LICENSE"
for prog in kindlebot kindlemt fbc boko go-comic-converter; do
    readelf -h "$bin/$prog" | grep AArch64
    if readelf -l "$bin/$prog" | grep INTERP; then echo "Dynamic interpreter: $prog"; exit 1; fi
done
# Exercise the exact ARM64 binaries without a network or real credentials.
mkdir "$work/emulated"
for prog in fbc boko go-comic-converter; do
    printf '#!/bin/sh\nexec qemu-aarch64-static "%s" "$@"\n' "$bin/$prog" > "$work/emulated/$prog"
    chmod +x "$work/emulated/$prog"
done
jq --arg root "$work" '.telegram_token="1:dummy" | .allowed_users=[1] | .data_dir=$root | .tool_dir=($root+"/emulated")' config.example.json > "$work/test.json"
qemu-aarch64-static "$bin/kindlebot" -config "$work/test.json" test-converter
CGO_ENABLED=0 KINDLEBOT_TOOLS="$work/emulated" go test -count=1 -run '^(TestLayouts|TestFB2ToKindleDocs|TestMOBIVolume|TestSpreadLayouts|TestPDFRebuild|TestCoverFB2|TestCoverVolumes)$' .
qemu-aarch64-static "$bin/kindlebot" rpc list | jq -e 'has("get") and has("save") and has("control") and has("status")'
echo '{}' | qemu-aarch64-static "$bin/kindlebot" -config "$work/test.json" rpc call get | jq -e '(.settings | fromjson | .telegram_token) == "" and .has_token'
tar -C "$work" -czf dist/KindleDeliveryBot-linux-arm64.tar.gz KindleDeliveryBot
(cd dist && sha256sum KindleDeliveryBot-linux-arm64.tar.gz > SHA256SUMS)
