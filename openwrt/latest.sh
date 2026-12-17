#!/bin/sh
# BusyBox ash. Read the token from the SSH terminal or bootstrap pipe only.
set +x
set -eu
umask 077
die() { printf '%s\n' "$*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die 'Run as root on OpenWrt.'
case "$(uname -m)" in aarch64|arm64) ;; *) die 'ARM64 required.' ;; esac

if ! command -v jq >/dev/null || ! command -v curl >/dev/null; then
    apk update
    apk add ca-bundle curl jq
fi
if [ -t 0 ]; then
    printf 'GitHub token (Contents: read): ' >&2
    read -r -s secret
    printf '\n' >&2
else
    read -r secret
fi
case "$secret" in ''|*[!A-Za-z0-9_]*) die 'Invalid GitHub token.' ;; esac

api=https://api.github.com/repos/Fnoide/KindleDeliveryBot
archive=KindleDeliveryBot-linux-arm64.tar.gz
work=$(mktemp -d /tmp/kindlebot.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
cd "$work"

# Pass Authorization on stdin. curl drops it on cross-host CDN redirects.
fetch() {
    printf 'Authorization: Bearer %s\n' "$secret" |
        curl -q --proto '=https' --proto-redir '=https' -fsSL --retry 2 \
            --connect-timeout 20 --max-time 600 -H @- -H "Accept: $2" \
            -o "$3" "$api/$1"
}

fetch releases/latest application/vnd.github+json release.json ||
    die 'Cannot read latest release. Check repository access and token permissions.'
version=$(jq -er '.tag_name | select(type == "string" and length > 0)' release.json)
asset_id() {
    jq -er --arg name "$1" '
        [.assets[] | select(.name == $name and .state == "uploaded") | .id]
        | select(length == 1) | .[0] | select(type == "number" and . > 0)
    ' release.json || die "Missing release asset: $1"
}
package_id=$(asset_id "$archive")
checksum_id=$(asset_id SHA256SUMS)
printf 'Downloading KindleDeliveryBot %s for ARM64\n' "$version"
fetch "releases/assets/$checksum_id" application/octet-stream SHA256SUMS
fetch "releases/assets/$package_id" application/octet-stream "$archive"
unset secret

# Check only the expected archive, never arbitrary paths from the manifest.
expected=$(awk -v file="$archive" 'NF == 2 && ($2 == file || $2 == ("*" file)) { print $1 }' SHA256SUMS)
actual=$(sha256sum "$archive")
[ "$expected" = "${actual%% *}" ] || die 'SHA-256 mismatch. Installation stopped.'
echo 'SHA-256 OK'
tar -xzf "$archive"
sh KindleDeliveryBot/openwrt/install.sh --deps
printf 'Installed KindleDeliveryBot %s. Update later with kindlebot-update\n' "$version"
