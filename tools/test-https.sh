#!/bin/sh
# Exercise the packaged installer with an existing LuCI in an isolated tree.
set -eu
project=$(pwd)
base=$(mktemp -d)
trap 'rm -rf "$base"' EXIT
cd "$base"
mkdir -p root/www/cgi-bin root/etc/init.d root/etc/kindlebot/amazon root/lib root/opt/kindlebot/data root/usr/bin mock pkg/bin
export base PATH="$base/mock:$PATH"
cp -R "$project/openwrt" "$project/install.sh" "$project/config.example.json" pkg/
sed -E 's#/(www|etc|usr|mnt|proc|opt|lib)/#../root/\1/#g' pkg/openwrt/install.sh >pkg/openwrt/test.sh
for bin in kindlebot kindlemt fbc boko go-comic-converter; do echo test > "pkg/bin/$bin"; done
echo '{"targets":{}}' > root/etc/kindlebot/config.json
echo fake >root/etc/kindlebot/amazon/record
echo saved >root/opt/kindlebot/data/queue.sqlite
touch root/www/cgi-bin/luci
printf '#!/bin/sh\necho aarch64\n' >mock/uname
printf '#!/bin/sh\necho "$@" >> "$base/apk.log"\n' >mock/apk
printf '#!/bin/sh\necho "$@" >> "$base/web.log"\n' >root/etc/init.d/uhttpd
printf '#!/bin/sh\necho "$@" >> "$base/bot.log"\n' >pkg/openwrt/kindlebot
cp pkg/openwrt/kindlebot root/etc/init.d/kindlebot
printf '#!/bin/sh\nexit 0\n' >root/etc/init.d/rpcd
cat >mock/uci <<'SH'
#!/bin/sh
case "$*" in
 "-q get uhttpd.main") echo uhttpd ;;
 "-q get uhttpd.main.cert") echo "$base/root/etc/uhttpd.crt" ;;
 "-q get uhttpd.main.listen_https") echo "$listener" ;;
 "-q get network.lan.ipaddr") echo 192.168.1.1/24 ;;
 "-q changes uhttpd") echo "$pending" ;;
 *) echo "$*" >>"$base/uci.log" ;;
esac
SH
chmod +x mock/* root/etc/init.d/*
run() {
    : >apk.log
    : >web.log
    : >uci.log
    : >bot.log
    sh pkg/openwrt/test.sh --deps
    cmp pkg/install.sh root/usr/bin/kindlebot-update
    cmp pkg/bin/kindlemt root/opt/kindlebot/bin/kindlemt
    cmp pkg/openwrt/luci/kindlebot.js root/www/luci-static/resources/view/kindlebot.js
    grep -qx fake root/etc/kindlebot/amazon/record
    grep -qx saved root/opt/kindlebot/data/queue.sqlite
    grep -qx '{"targets":{}}' root/etc/kindlebot/config.json
    grep -qx start bot.log
}
export listener='' pending=''
run
grep -qx 'add luci-ssl' apk.log
grep -qx 'add_list uhttpd.main.listen_https=192.168.1.1:443' uci.log
grep -qx 'commit uhttpd' uci.log
grep -qx restart web.log
touch root/lib/libustream-ssl.so
echo cert >root/etc/uhttpd.crt
listener='0.0.0.0:8443'
run
test ! -s uci.log
test ! -s web.log
if grep -q 'luci-ssl' apk.log; then exit 1; fi
listener=''
pending='uhttpd.main.home=/tmp/test'
run
test ! -s uci.log
echo 'HTTPS upgrade checks passed'
