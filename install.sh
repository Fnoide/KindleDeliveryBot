#!/bin/sh
# Public bootstrap and /usr/bin/kindlebot-update. Parse the entire function
# before running it and never let subprocesses consume the shell's input.
install_latest() (
    set -eu
    umask 077
    die() { printf '%s\n' "$*" >&2; exit 1; }
    [ "$(id -u)" = 0 ] || die 'Run as root on OpenWrt.'
    case "$(uname -m)" in aarch64|arm64) ;; *) die 'ARM64 required.' ;; esac
    command -v apk >/dev/null || die 'OpenWrt 25.12 with apk required.'
    if ! command -v curl >/dev/null; then
        apk update
        apk add ca-bundle curl
    fi

    base=https://github.com/Fnoide/KindleDeliveryBot/releases/latest/download
    archive=KindleDeliveryBot-linux-arm64.tar.gz
    work=$(mktemp -d /tmp/kindlebot.XXXXXXXX)
    trap 'rm -rf "$work"' EXIT
    trap 'exit 1' HUP INT TERM
    cd "$work"
    fetch() {
        curl -q --proto '=https' --proto-redir '=https' -fsSL --retry 2 \
            --connect-timeout 20 --max-time 600 -o "$1" "$base/$1"
    }

    echo 'Downloading the latest stable KindleDeliveryBot for ARM64...'
    fetch SHA256SUMS || die 'Cannot download SHA256SUMS from GitHub Releases.'
    expected=$(awk -v file="$archive" 'NF == 2 && ($2 == file || $2 == ("*" file)) { print $1 }' SHA256SUMS)
    [ "${#expected}" = 64 ] || die 'Missing or invalid checksum.'
    fetch "$archive" || die 'Cannot download the ARM64 bundle.'
    actual=$(sha256sum "$archive")
    [ "$expected" = "${actual%% *}" ] || die 'SHA-256 mismatch. Installation stopped.'
    echo 'SHA-256 OK'
    tar -xzf "$archive"
    [ -s KindleDeliveryBot/install.sh ] || die 'Release lacks the public updater.'
    sh KindleDeliveryBot/openwrt/install.sh --deps
    echo 'Installed. Update later with kindlebot-update'
)
install_latest </dev/null
