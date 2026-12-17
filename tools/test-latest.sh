#!/bin/sh
# Exercise the installer against a local release with no network or root rights.
set -eu
source_dir=$(pwd)
fixture=$(mktemp -d)
export fixture
trap 'rm -rf "$fixture"' EXIT
cd "$fixture"
mkdir -p bin KindleDeliveryBot/openwrt
printf '#!/bin/sh\necho 0\n' > bin/id
printf '#!/bin/sh\necho aarch64\n' > bin/uname
cat > bin/curl <<'SH'
#!/bin/sh
set -eu
case "$*" in *fake_secret*) echo 'Token exposed in argv' >&2; exit 1 ;; esac
read -r header
[ "$header" = 'Authorization: Bearer fake_secret' ]
while [ "$1" != -o ]; do shift; done
case "$3" in
    */releases/latest) file=metadata ;;
    */releases/assets/42) file=SHA256SUMS ;;
    */releases/assets/43) file=KindleDeliveryBot-linux-arm64.tar.gz ;;
    *) exit 1 ;;
esac
cp "$fixture/$file" "$2"
SH
chmod +x bin/*
export PATH="$fixture/bin:$PATH"
cat > KindleDeliveryBot/openwrt/install.sh <<'SH'
set -eu
[ "$1" = --deps ]
[ -z "${secret:-}" ]
pwd > "$fixture/installed"
SH
name=KindleDeliveryBot-linux-arm64.tar.gz
tar -czf "$name" KindleDeliveryBot
sha256sum "$name" > SHA256SUMS
cat > metadata <<'JSON'
{"tag_name":"v2.1.0","assets":[
  {"name":"unrelated","id":9,"state":"uploaded"},
  {"name":"KindleDeliveryBot-linux-arm64.tar.gz","id":43,"state":"uploaded"},
  {"name":"SHA256SUMS","id":42,"state":"uploaded"}
]}
JSON
run() { printf 'fake_secret\n' | sh "$source_dir/openwrt/latest.sh"; }
run
test -s installed
test ! -d "$(cat installed)"
rm installed
printf 'modified' >> "$name"
if run; then echo 'Accepted corrupt archive' >&2; exit 1; fi
test ! -e installed
echo '{"tag_name":"v2.1.0","assets":[]}' > metadata
if run; then echo 'Accepted incomplete release' >&2; exit 1; fi
test ! -e installed
echo 'Installer checks passed'
