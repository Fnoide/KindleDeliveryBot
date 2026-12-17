#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
umask 077
mkdir -p /opt/kindlebot/kindlebot /etc/kindlebot/keys
cp kindlebot/*.py /opt/kindlebot/kindlebot/
cp openwrt/kindlebot /etc/init.d/kindlebot
chmod 755 /etc/init.d/kindlebot
if [ ! -f /etc/kindlebot/config.json ]; then
    cp config.example.json /etc/kindlebot/config.json
fi
chmod 600 /etc/kindlebot/config.json
echo "Edit /etc/kindlebot/config.json, then run: cd /opt/kindlebot && python3 -m kindlebot check"
