#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
umask 077
for name in kindlebot fbc boko go-comic-converter; do
    test -s "bin/$name" || { echo "Missing bin/$name. Use the ARM64 bundle."; exit 1; }
done
case "$(uname -m)" in aarch64|arm64) ;; *) echo "ARM64 required"; exit 1 ;; esac
mkdir -p /opt/kindlebot/bin /etc/kindlebot/keys
if [ -x /etc/init.d/kindlebot ]; then
    /etc/init.d/kindlebot stop
fi
for name in kindlebot fbc boko go-comic-converter; do
    cp "bin/$name" "/opt/kindlebot/bin/$name.new"
    chmod 755 "/opt/kindlebot/bin/$name.new"
    mv "/opt/kindlebot/bin/$name.new" "/opt/kindlebot/bin/$name"
done
cp openwrt/kindlebot /etc/init.d/kindlebot
chmod 755 /etc/init.d/kindlebot
if [ ! -f /etc/kindlebot/config.json ]; then
    cp config.example.json /etc/kindlebot/config.json
fi
chmod 600 /etc/kindlebot/config.json
echo "Edit /etc/kindlebot/config.json, then run /opt/kindlebot/bin/kindlebot check"
