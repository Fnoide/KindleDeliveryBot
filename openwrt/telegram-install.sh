#!/bin/sh
# Invoked by the LuCI job. No credentials in arguments or shell variables.
set -eu
umask 077
cd /opt/kindlebot/bin
test "$(uname -m)" = aarch64 || test "$(uname -m)" = arm64
id -u nobody >/dev/null
if [ ! -x telegram-bot-api ] || [ ! -s telegram-installed.sha256 ] || [ "$(cat telegram-api.sha256)" != "$(cat telegram-installed.sha256)" ]; then
    work=$(mktemp -d /opt/kindlebot/.telegram.XXXXXXXX)
    trap 'rm -rf "$work"' EXIT
    trap 'exit 1' HUP INT TERM
    (
        cd "$work"
        archive=telegram-bot-api-linux-arm64.tar.gz
        curl -q --proto '=https' --proto-redir '=https' -fsSL --retry 2 \
            --connect-timeout 15 --max-time 180 -o "$archive" \
            "https://github.com/Fnoide/KindleDeliveryBot/releases/download/v3.1.0/$archive"
        expected=$(cat /opt/kindlebot/bin/telegram-api.sha256)
        actual=$(sha256sum "$archive")
        [ "${#expected}" = 64 ] && [ "$expected" = "${actual%% *}" ] || exit 1
        tar -xzf "$archive"
        chmod 755 telegram-bot-api
        ./telegram-bot-api --version
        mv telegram-bot-api /opt/kindlebot/bin/telegram-bot-api
    )
    cp telegram-api.sha256 telegram-installed.sha256
fi
cache=/opt/kindlebot-telegram
[ ! -L "$cache" ] || exit 1
if [ ! -d "$cache" ]; then
    mkdir "$cache"
    chown nobody "$cache"
fi
test "$(ls -nd "$cache" | awk '{print $3}')" = "$(id -u nobody)"
chmod 700 "$cache"
