#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
umask 077
for name in kindlebot fbc boko go-comic-converter; do
    test -s "bin/$name" || { echo "Missing bin/$name. Use the ARM64 bundle."; exit 1; }
done
case "$(uname -m)" in aarch64|arm64) ;; *) echo "ARM64 required"; exit 1 ;; esac
if [ "${1:-}" = "--deps" ]; then
    apk update
    if [ ! -f /www/cgi-bin/luci ]; then
        apk add luci-ssl
    fi
    apk add ca-bundle openssh-client openssh-keygen luci-base rpcd
fi
test -s openwrt/latest.sh || { echo "Missing updater"; exit 1; }
for asset in kindlebot kindlebot.js menu.json acl.json; do
    test -s "openwrt/luci/$asset" || { echo "Missing LuCI asset: $asset"; exit 1; }
done
test -x /etc/init.d/rpcd || { echo "Install LuCI and rpcd first"; exit 1; }
mkdir -p /opt/kindlebot/bin /etc/kindlebot/keys
running=0
if [ -x /etc/init.d/kindlebot ]; then
    if /etc/init.d/kindlebot running >/dev/null 2>&1; then running=1; fi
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
    if grep -qs ' /mnt/storage ' /proc/mounts; then
        mkdir -p /mnt/storage/kindlebot
    else
        echo "Choose an existing data directory on persistent storage in LuCI."
    fi
fi
chmod 600 /etc/kindlebot/config.json
cp openwrt/latest.sh /usr/bin/kindlebot-update.new
chmod 700 /usr/bin/kindlebot-update.new
mv /usr/bin/kindlebot-update.new /usr/bin/kindlebot-update

umask 022
mkdir -p /usr/libexec/rpcd /usr/share/luci/menu.d /usr/share/rpcd/acl.d /www/luci-static/resources/view
cp openwrt/luci/kindlebot /usr/libexec/rpcd/kindlebot
chmod 755 /usr/libexec/rpcd/kindlebot
cp openwrt/luci/menu.json /usr/share/luci/menu.d/luci-app-kindlebot.json
cp openwrt/luci/acl.json /usr/share/rpcd/acl.d/luci-app-kindlebot.json
cp openwrt/luci/kindlebot.js /www/luci-static/resources/view/kindlebot.js
chmod 644 /usr/share/luci/menu.d/luci-app-kindlebot.json /usr/share/rpcd/acl.d/luci-app-kindlebot.json /www/luci-static/resources/view/kindlebot.js
/etc/init.d/rpcd restart
if [ "$running" = 1 ]; then /etc/init.d/kindlebot start; fi
echo "LuCI: Services -> KindleDeliveryBot. Log in again after rpcd restart."
