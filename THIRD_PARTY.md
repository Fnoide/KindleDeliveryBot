# Конвертеры в сборке ARM64

В комплект входят отдельные исполняемые программы. Бот вызывает их через командную строку. Лицензии программ сохраняются.

- [FB2CNG v2.1.2](https://github.com/rupor-github/fb2cng/tree/v2.1.2) · GPL-3.0 · [исходники](https://github.com/rupor-github/fb2cng/archive/refs/tags/v2.1.2.tar.gz). Используется оригинальный fbc-linux-arm64.zip с проверкой SHA-256.
- [Boko v0.6.0](https://github.com/zacharydenton/boko/tree/v0.6.0) · GPL-3.0-or-later · [исходники с Cargo.lock](https://crates.io/api/v1/crates/boko/0.6.0/download). Цель сборки aarch64-unknown-linux-musl.
- [go-comic-converter v3.6.0](https://github.com/celogeek/go-comic-converter/tree/v3.6.0) · MIT · Copyright 2022 Celogeek. Локальная модификация в tools/buildcomic отключает чтение PDF и зависимость от MuPDF. Остальные форматы обрабатывает код проекта Celogeek.

Тексты лицензий поставляются в каталоге bin. Команды для сборки находятся в tools/bundle.sh. Список модулей бота и их версии приведены в go.mod и go.sum. Docker-образ Calibre в архив не входит.
