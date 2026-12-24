#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
umask 077
for name in kindlebot kindlemt fbc boko go-comic-converter; do
    test -s "bin/$name" || { echo "Missing bin/$name. Use the ARM64 bundle."; exit 1; }
done
case "$(uname -m)" in aarch64|arm64) ;; *) echo "ARM64 required"; exit 1 ;; esac
if [ "${1:-}" = "--deps" ]; then
    apk update
    if [ ! -f /www/cgi-bin/luci ] || [ -x /etc/init.d/uhttpd ]; then
        reload_web=0
        # Keep a working OpenSSL/wolfSSL provider. luci-ssl pulls in
        # libustream-mbedtls, which conflicts with those packages.
        if [ ! -f /lib/libustream-ssl.so ]; then
            apk add luci-ssl
            reload_web=1
        else
            if [ ! -f /www/cgi-bin/luci ]; then apk add luci-light; fi
            if [ ! -x /usr/sbin/px5g ] && [ ! -x /usr/bin/openssl ] && [ ! -s /etc/uhttpd.crt ]; then
                apk add px5g-mbedtls
                reload_web=1
            fi
        fi
        if [ -x /etc/init.d/uhttpd ] && uci -q get uhttpd.main >/dev/null; then
            cert=$(uci -q get uhttpd.main.cert || echo /etc/uhttpd.crt)
            if [ ! -s "$cert" ]; then reload_web=1; fi
            # Never replace custom listeners, commit pending user changes
            # or create a new wildcard HTTPS binding.
            if [ -z "$(uci -q get uhttpd.main.listen_https || true)" ] && [ -z "$(uci -q changes uhttpd)" ]; then
                lan=$(uci -q get network.lan.ipaddr || true)
                lan=${lan%%/*}
                if echo "$lan" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$' && [ "$lan" != 0.0.0.0 ]; then
                    uci add_list "uhttpd.main.listen_https=$lan:443"
                    uci commit uhttpd
                    reload_web=1
                else
                    echo "Set a LAN HTTPS listener in /etc/config/uhttpd to link Amazon."
                fi
            fi
            if [ "$reload_web" = 1 ] && /etc/init.d/uhttpd running; then /etc/init.d/uhttpd restart; fi
        fi
    fi
    apk add ca-bundle curl luci-base rpcd cgi-io
fi
test -s install.sh || { echo "Missing updater"; exit 1; }
test -s openwrt/telegram-api.sha256 || { echo "Missing Telegram checksum"; exit 1; }
for asset in kindlebot kindlebot.js menu.json acl.json; do
    test -s "openwrt/luci/$asset" || { echo "Missing LuCI asset: $asset"; exit 1; }
done
test -x /etc/init.d/rpcd || { echo "Install LuCI and rpcd first"; exit 1; }
mkdir -p /opt/kindlebot/bin /etc/kindlebot/amazon
running=0
if [ -x /etc/init.d/kindlebot ]; then
    if /etc/init.d/kindlebot running >/dev/null 2>&1; then running=1; fi
    /etc/init.d/kindlebot stop
fi
for name in kindlebot kindlemt fbc boko go-comic-converter; do
    cp "bin/$name" "/opt/kindlebot/bin/$name.new"
    chmod 755 "/opt/kindlebot/bin/$name.new"
    mv "/opt/kindlebot/bin/$name.new" "/opt/kindlebot/bin/$name"
done
cp openwrt/kindlebot /etc/init.d/kindlebot
chmod 755 /etc/init.d/kindlebot
cp openwrt/kindlebot-api /etc/init.d/kindlebot-api
chmod 755 /etc/init.d/kindlebot-api
cp openwrt/telegram-install.sh openwrt/telegram-api.sha256 /opt/kindlebot/bin/
chmod 700 /opt/kindlebot/bin/telegram-install.sh
if [ ! -f /etc/kindlebot/config.json ]; then
    cp config.example.json /etc/kindlebot/config.json
    echo "Choose a data directory in LuCI. It will be created on save."
fi
chmod 600 /etc/kindlebot/config.json
cp install.sh /usr/bin/kindlebot-update.new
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
if [ "$running" = 1 ] && grep -q '"targets"' /etc/kindlebot/config.json; then
    /etc/init.d/kindlebot start
else
    echo "Link your Amazon account in LuCI and save settings before starting the bot."
fi
echo "LuCI: Services -> KindleDeliveryBot. Log in again after rpcd restart."
