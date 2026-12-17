#!/bin/sh
# Simulate a public release. The bootstrap must work over a pipe and without
# stdin, credentials, jq, GitHub API calls, network access or real root rights.
set -eu
source_dir=$(pwd)
fixture=$(mktemp -d)
export fixture
trap 'rm -rf "$fixture"' EXIT
cd "$fixture"
mkdir -p bin KindleDeliveryBot/openwrt
printf '#!/bin/sh\necho 0\n' > bin/id
printf '#!/bin/sh\necho aarch64\n' > bin/uname
printf '#!/bin/sh\nexit 1\n' > bin/apk
cat > bin/curl <<'SH'
#!/bin/sh
set -eu
case "$*" in *Authorization*|*api.github.com*|*@-*) exit 1 ;; esac
while [ "$1" != -o ]; do shift; done
[ "$3" = "https://github.com/Fnoide/KindleDeliveryBot/releases/latest/download/$2" ]
cp "$fixture/$2" "$2"
SH
chmod +x bin/*
export PATH="$fixture/bin:$PATH"
cat > KindleDeliveryBot/openwrt/install.sh <<'SH'
set -eu
[ "$1" = --deps ]
pwd > "$fixture/installed"
SH
cp "$source_dir/install.sh" KindleDeliveryBot/
name=KindleDeliveryBot-linux-arm64.tar.gz
tar -czf "$name" KindleDeliveryBot
sha256sum "$name" > SHA256SUMS
cat "$source_dir/install.sh" | sh
test -s installed
test ! -d "$(cat installed)"
rm installed
run() { sh "$source_dir/install.sh" </dev/null; }
run
test -s installed
rm installed
printf 'modified' >> "$name"
if run; then echo 'Accepted corrupt archive' >&2; exit 1; fi
test ! -e installed
printf 'missing\n' > SHA256SUMS
if run; then echo 'Accepted incomplete release' >&2; exit 1; fi
test ! -e installed
echo 'Public installer checks passed'
