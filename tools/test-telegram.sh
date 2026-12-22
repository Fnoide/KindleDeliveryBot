#!/bin/sh
# Exercise the installer inside an isolated tree. No privileges or network.
set -eu
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export tmp
mkdir -p "$tmp/opt/kindlebot/bin" "$tmp/bin" "$tmp/package"
sed 's|/opt/kindlebot|$tmp/opt/kindlebot|g' openwrt/telegram-install.sh > "$tmp/setup.sh"
cd "$tmp"
printf '#!/bin/sh\necho aarch64\n' >bin/uname
printf '#!/bin/sh\necho 65534\n' >bin/id
printf '#!/bin/sh\nexit 0\n' >bin/chown
printf '#!/bin/sh\necho "drwx------ 2 65534 65534"\n' >bin/ls
cat >bin/curl <<'SH'
#!/bin/sh
set -eu
while [ "$1" != "-o" ]; do shift; done
test "$3" = "https://github.com/Fnoide/KindleDeliveryBot/releases/download/v3.1.0/telegram-bot-api-linux-arm64.tar.gz"
cp "$tmp/asset" "$2"
SH
printf '#!/bin/sh\ntest "$1" = "--version"\n' >package/telegram-bot-api
chmod +x bin/* package/telegram-bot-api
tar -C package -czf asset .
export PATH="$tmp/bin:$PATH"
echo 'bad' >opt/kindlebot/bin/telegram-api.sha256
if sh setup.sh; then echo 'accepted wrong hash' >&2; exit 1; fi
test ! -e opt/kindlebot/bin/telegram-bot-api
sha256sum asset | cut -d ' ' -f1 >opt/kindlebot/bin/telegram-api.sha256
sh setup.sh
test -x opt/kindlebot/bin/telegram-bot-api
test -d opt/kindlebot-telegram
mv asset asset.unavailable
sh setup.sh
echo 'Telegram installer verified'
