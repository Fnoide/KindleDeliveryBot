#!/bin/sh
set -eu
[ "$(uname -m)" = aarch64 ]
apk add --no-cache git clang lld cmake ninja g++ linux-headers openssl-dev openssl-libs-static zlib-dev zlib-static gperf binutils
git init /build
cd /build
git fetch --depth 1 https://github.com/tdlib/telegram-bot-api.git 5df614c91dab8662cfbb24a501ec89949fdcfebb
git checkout --detach FETCH_HEAD
git submodule update --init --depth 1
export CC=clang CXX=clang++
cmake -S . -B out -G Ninja -DCMAKE_BUILD_TYPE=Release -DCMAKE_EXE_LINKER_FLAGS="-fuse-ld=lld -static" \
    -DCMAKE_CXX_FLAGS_RELEASE="-O1 -DNDEBUG" -DOPENSSL_USE_STATIC_LIBS=TRUE -DZLIB_USE_STATIC_LIBS=ON \
    -DCMAKE_POLICY_VERSION_MINIMUM=3.10
cmake --build out -j 4 --target telegram-bot-api
mkdir /package
cp out/telegram-bot-api /package/
cp LICENSE_1_0.txt /package/ 2>/dev/null || cp LICENSE* /package/
cp td/LICENSE* /package/LICENSE-TDLib
cd /package
strip telegram-bot-api
readelf -h telegram-bot-api | grep AArch64
if readelf -l telegram-bot-api | grep INTERP; then exit 1; fi
./telegram-bot-api --version
tar -czf /out/telegram-bot-api-linux-arm64.tar.gz .
sha256sum /out/telegram-bot-api-linux-arm64.tar.gz
