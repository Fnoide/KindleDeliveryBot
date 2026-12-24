# Конвертеры в сборке ARM64

В комплект входят отдельные исполняемые программы. Бот вызывает их через командную строку. Лицензии программ сохраняются.

- [FB2CNG v2.1.2](https://github.com/rupor-github/fb2cng/tree/v2.1.2) · GPL-3.0 · [исходники](https://github.com/rupor-github/fb2cng/archive/refs/tags/v2.1.2.tar.gz). Используется оригинальный fbc-linux-arm64.zip с проверкой SHA-256.
- [Boko v0.6.0](https://github.com/zacharydenton/boko/tree/v0.6.0) · GPL-3.0-or-later · [исходники с Cargo.lock](https://crates.io/api/v1/crates/boko/0.6.0/download). Цель сборки aarch64-unknown-linux-musl.
- [go-comic-converter v3.6.0](https://github.com/celogeek/go-comic-converter/tree/v3.6.0) · MIT · Copyright 2022 Celogeek. Локальная модификация в tools/buildcomic отключает чтение PDF и зависимость от MuPDF. Остальные форматы обрабатывает код проекта Celogeek.

Тексты лицензий поставляются в каталоге bin. Команды для сборки находятся в tools/bundle.sh. Список модулей бота и их версии приведены в go.mod и go.sum. Docker-образ Calibre в архив не входит.

## Вёрстка комиксов

Для обработки PDF используется github.com/benoitkugler/pdf v0.0.18 с pstokenizer v1.0.1 и github.com/hhrutter/lzw v1.0.0. Разбор HTML использует golang.org/x/net, обработка сканов и шрифта Go Regular — golang.org/x/image. Уведомления и лицензии находятся в [licenses](licenses/).

## Клиент Send to Kindle

Каталог [internal/stk](internal/stk) содержит адаптированный клиент [cyrgim/stk v0.1.0](https://github.com/cyrgim/stk/tree/v0.1.0). Регистрация и формат сохранённых данных совместимы с предыдущей версией. Операции Kindle Docs адаптированы по [stkclient v0.3.0](https://github.com/maxdjohnson/stkclient/tree/v0.3.0).

```
MIT License

Copyright © 2026 Cyril Migeon
Copyright © 2022 Max Johnson

This package is a Go port of the Send to Kindle protocol work first published as
stkclient (https://github.com/maxdjohnson/stkclient) by Max Johnson, whose copyright
notice is retained above in accordance with that project's MIT licence.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Необязательный сервер Telegram

[Telegram Bot API 10.5](https://github.com/tdlib/telegram-bot-api/tree/5df614c91dab8662cfbb24a501ec89949fdcfebb) и [TDLib](https://github.com/tdlib/td/tree/f10611ee1f03f91ddae8185483a1ccfd3d664668) собраны из исходников [сценарием ARM64](tools/telegram-build.sh) на Alpine Linux. Тексты Boost Software License приложены в отдельном архиве сервера. При статической сборке используются [OpenSSL](https://www.openssl.org/source/license.html), [zlib](https://zlib.net/zlib_license.html), [musl](https://git.musl-libc.org/cgit/musl/tree/COPYRIGHT) и [библиотеки GCC](https://www.gnu.org/licenses/gcc-exception-3.1.html).

## Клиент MTProto

Отдельный процесс `kindlemt` использует [gotd/td v0.180.0](https://github.com/gotd/td/tree/v0.180.0) и [rsc.io/qr v0.2.0](https://pkg.go.dev/rsc.io/qr@v0.2.0). Лицензии модулей включены в `licenses/mtproto` архива ARM64. Это сторонний клиент Telegram. Telegram и Z-Library не участвуют в разработке проекта.
