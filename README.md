# KindleDeliveryBot

Telegram-бот для Kindle Paperwhite 12 с джейлбрейком и NanoPi R3S с OpenWrt 25.12. Бот и конвертер работают на NanoPi. Компьютер с постоянно запущенным Calibre не нужен.

## Как отправить книгу

1. В личном чате с ботом отправьте `/start`.
2. Нажмите **Paperwhite 12** → **Kindle · /mnt/us/documents/Books**, **KOReader · /mnt/us/Books** или **KOReader · /mnt/us/Manga**. Для облака выберите **Через Amazon** и адрес `@kindle.com`.
3. Выберите **Авто**, **Без конвертации**, конкретный формат или **Манга**. Нажмите **⭐ В избранное** для повторного использования всех трёх настроек.
4. Прикрепите файл как документ. Можно отправить несколько подряд. Маршрут сохраняется до смены, в том числе при перезагрузке. Для следующего маршрута снова нажмите `/start`.
5. В `/queue` можно проверить результат, повторить или отменить ожидающее задание. `/cancel` сбрасывает выбор, уже принятые задания остаются. Кнопка ✕ в главном меню удаляет запись из избранного.

| Выбор | Что происходит в режиме «Авто» |
|---|---|
| Штатная читалка | AZW, AZW3, MOBI, PDF, TXT передаются как есть. Другие поддерживаемые входы конвертируются в AZW3. |
| KOReader | EPUB, FB2, CBZ, PDF, DjVu, TXT, MOBI, RTF, HTML, HTM, DOC передаются как есть. Остальные входы конвертируются в EPUB. |
| Amazon | EPUB, PDF, TXT, RTF, DOCX, DOC, HTML и HTM отправляются вложением. Другие поддерживаемые книги конвертируются в EPUB. |
| Манга | Для CBZ, CBR, CB7 конвертер разделяет широкие развороты справа налево и использует размер 1264 × 1680. Результат — AZW3 для штатной читалки, EPUB для KOReader или Amazon. Для обычной манги в CBZ с готовыми страницами на KOReader лучше «Без конвертации». |

Бот также принимает FBZ, FB2.ZIP, ODT, LIT, PRC, PDB, HTMLZ и TXTZ. Конвертация зависит от содержимого и версии Calibre. Старый DOC передаётся только в оригинале. Для конвертации сохраните его в DOCX. Для сканов PDF и DjVu предпочтителен исходник в KOReader. Распознавания текста и снятия DRM нет. Повреждённые, зашифрованные и некоторые RAR-архивы могут не открыться. В режиме «Без конвертации» прямая доставка допускает и форматы, которые выбранная читалка сама не открывает.

**Разница между маршрутами.** По SSH книга записывается в конкретную папку, проверяется SHA-256 и только затем получает итоговое имя. Одинаковая книга с тем же именем считается доставленной. При другом содержимом бот просит переименовать файл. Папка в `documents` не создаёт коллекцию Amazon. Статус «На Kindle» подтверждает запись на диск. Штатная библиотека может обновить индекс позже. В KOReader при необходимости обновите список файлов.

При отправке через Amazon папку и обработку определяет сервис. Статус «Принято SMTP» означает приём письма почтовым сервером. Проверьте возможный запрос подтверждения от Amazon, затем синхронизируйте Kindle. Пароль Amazon нигде не требуется.

## 1. Подготовьте NanoPi

Пример предполагает 64-битный OpenWrt 25.12 с `apk`, доступ к Telegram и Docker Hub, постоянный накопитель ext4 в `/mnt/storage` и вход по SSH на NanoPi с правами root. Проверьте именно свою сборку. Для Docker, временных файлов и томов манги оставьте несколько ГБ свободного места. Не используйте для очереди RAM-диск `/tmp`. Все пути и адреса ниже — примеры.

Если вы клонировали репозиторий с GitHub, соберите архив из корня проекта. В него попадут только файлы текущего коммита.

```sh
git archive --format=tar.gz --prefix=KindleDeliveryBot/ -o KindleDeliveryBot.tar.gz HEAD
```

Передайте архив на NanoPi, указав свой адрес. Пример команды для PowerShell из папки проекта

```powershell
scp -O .\KindleDeliveryBot.tar.gz root@192.168.1.1:/tmp/
```

Дальше команды выполняются в оболочке **NanoPi**.

```sh
ubus call system board
df -h
free -m
mount | grep ' /mnt/storage '
```

Если накопитель не смонтирован, сначала настройте постоянное монтирование. При другом пути замените его в командах и конфигурации.

```sh
cd /tmp
tar -xzf KindleDeliveryBot.tar.gz
cd /tmp/KindleDeliveryBot
apk update
apk add python3 python3-sqlite3 ca-bundle openssh-client openssh-keygen
python3 -c 'import sqlite3, ssl, email, smtplib, urllib.request, zipfile, hashlib; print(sqlite3.sqlite_version)'
ssh -V
mkdir -p /mnt/storage/kindlebot
chmod 700 /mnt/storage/kindlebot
sh openwrt/install.sh
```

Требуются Python 3.11+ и SQLite 3.35+. Сторонних Python-пакетов нет. Проверьте, что `ssh -V` показывает OpenSSH. Установщик копирует код в `/opt/kindlebot`, создаёт службу и шаблон `/etc/kindlebot/config.json`. Повторная установка сохраняет существующую конфигурацию. Перед обновлением остановите службу.

## 2. Подготовьте конвертер

Для режима без конвертации можно указать `"converter_image": null` и пропустить этот шаг. В остальных случаях установите Docker. Если он уже настроен, используйте его текущий каталог данных при достаточном свободном месте. Изменение каталога у работающей установки делает прежние образы и контейнеры недоступными до возврата настройки.

```sh
apk add dockerd docker
```

Только для новой установки Docker на отдельном диске

```sh
mkdir -p /mnt/storage/docker
uci set dockerd.globals.data_root='/mnt/storage/docker'
uci commit dockerd
/etc/init.d/dockerd enable
/etc/init.d/dockerd restart
```

Дождитесь запуска демона. Проверьте путь хранения, доступность cgroups и соберите образ на самом NanoPi.

```sh
docker info
cd /tmp/KindleDeliveryBot
docker build -t kindle-calibre:1 converter
```

Для каждой конвертации запускается отдельный контейнер Debian с Calibre от UID 65534, без сети, с доступом к одной входной книге и временной папке. Токен, конфиг и SSH-ключ внутрь не передаются. Одновременно обрабатывается одна книга. По умолчанию задано одно ядро, 768 МБ памяти и 20 минут. Выберите `converter_memory` с учётом свободной памяти роутера. Большие комиксы могут превысить лимит. При ошибках cgroups проверьте поддержку ограничений ядром своей сборки. Тест в шаге 5 показывает вывод Docker.

## 3. Подключите Kindle по Wi-Fi

1. Закрепите IP ридера в DHCP. NanoPi должен видеть этот IP через домашнюю сеть. Не пробрасывайте SSH ридера в интернет.
2. Создайте на NanoPi отдельный ключ. При повторной установке используйте уже имеющийся ключ.

```sh
cd /etc/kindlebot/keys
ssh-keygen -t ed25519 -N '' -f pw12
cat pw12.pub
```

3. В KOReader откройте настройки SSH-сервера. Добавьте одну строку **публичного** ключа из `pw12.pub` в показанный плагином файл `settings/SSH/authorized_keys` внутри каталога KOReader. Например, через USB в `koreader/settings/SSH/authorized_keys`. Сохраните имеющиеся ключи, используйте UTF-8 без BOM и переносы LF. Приватный `pw12` остаётся на NanoPi. Включите аутентификацию по ключам. Не включайте вход без пароля и ключа.
4. Запустите SSH-сервер KOReader, проверьте порт (обычно 2222) и сеть. Этот сервер работает, пока доступен соответствующий плагин. Если нужна доставка при закрытом KOReader, используйте отдельный SSH-сервер вашей прошивки с входом по ключу, например через Jobman при наличии такой настройки. Укажите его порт и путь к ключу. Даже с SSH от KOReader можно отправить файл в `documents` и потом открыть штатную библиотеку.
5. Один раз подключитесь вручную. Перед подтверждением сверьте отпечаток ключа сервера по доверенному каналу, например через USB. При изменении ключа сначала выясните причину.

```sh
cd /etc/kindlebot/keys
ssh -F /dev/null -o IdentitiesOnly=yes -o UserKnownHostsFile=/etc/kindlebot/keys/known_hosts \
    -i /etc/kindlebot/keys/pw12 -p 2222 root@192.168.1.52 \
    'ls -ld /mnt/us/documents && command -v sha256sum && df -h /mnt/us'
```

Бот подключается без интерактивного ввода и требует известный ключ сервера. Если ридер спит, Wi-Fi выключен или SSH остановлен, бот сохраняет задание и увеличивает интервал повторов с 30 секунд до 15 минут. После пробуждения нажмите «Повторить» в `/queue`, чтобы не ждать. При ошибке прав или ключа исправьте настройки и повторите задание вручную.

## 4. Настройте Telegram и Amazon

Откройте `vi /etc/kindlebot/config.json`. Пароли и токены вводите только на NanoPi. Не помещайте рабочий конфиг в архивы для публикации.

- Создайте отдельного бота командой `/newbot` у [BotFather](https://t.me/BotFather). Запишите `telegram_token`. Не запускайте для него второй обработчик или webhook.
- Замените `allowed_users` на список числовых ID доверенных пользователей. Свой ID можно получить, написав боту до запуска и локально вызвав `getUpdates` как показано ниже. Доступ разрешён только в личных чатах. Каждый пользователь видит свои задания и избранное. Устройства, исходящие почтовые настройки и папка inbox общие.
- В `devices` укажите IP, порт и пути ключей. Для второго ридера скопируйте объект `pw12` под новым коротким идентификатором. В `folders` можно добавлять папки внутри `/mnt/us`. Значение `reader` задаёт правила конвертации. Используйте `stock` для штатной библиотеки в `/mnt/us/documents` или `ko` для KOReader. Ключи устройств и папок состоят из латинских букв, цифр, дефиса и подчёркивания, максимум 20 символов. Не переиспользуйте идентификаторы для другого ридера при наличии ожидающих книг.
- В разделе `smtp` укажите сервер, логин, пароль приложения, адрес отправителя `sender` и порт. Используйте `ssl` для TLS с начала соединения (часто 465) или `starttls` для обязательного перехода на TLS (часто 587). В Amazon откройте **Manage Your Content and Devices → Preferences → Personal Document Settings**. Добавьте `sender` в список одобренных отправителей. Скопируйте адреса Kindle в `accounts` или оставьте пустой список и введите адрес в самом боте. Поддержаны адреса в домене `@kindle.com`.
- Порог `max_attachment_mb` задан для исходного вложения до кодирования письма. Оставьте запас под Base64 и заголовки. При ограничении почтового сервера 25 МБ разумная начальная настройка — 17 МБ. Для больших томов используйте Wi-Fi.
- Для запуска одного маршрута можно задать `"smtp": null` или `"devices": {}`. По умолчанию в шаблоне включены оба, заполните их перед проверкой.

Чтобы узнать ID, сначала укажите токен в конфиге и отправьте созданному боту сообщение. Следующая команда выводит только данные отправителей последних личных сообщений. Выберите свой ID, не добавляйте незнакомые аккаунты.

```sh
cd /opt/kindlebot
python3 - <<'PY'
import json
from kindlebot.telegram import Telegram
with open('/etc/kindlebot/config.json') as f:
    bot = Telegram(json.load(f)['telegram_token'])
for u in bot.call('getUpdates', timeout=1):
    m = u.get('message', {})
    if m.get('chat', {}).get('type') == 'private':
        print(m['from']['id'], m['from'].get('username', ''))
PY
```

## 5. Проверьте и запустите

```sh
cd /opt/kindlebot
python3 -m kindlebot check
python3 -m kindlebot test-converter
/etc/init.d/kindlebot enable
/etc/init.d/kindlebot start
logread -e kindlebot
```

`check` проверяет наличие конфигурации, файлов ключей, доступность SQLite и Telegram. `test-converter` отдельно тестирует TXT → AZW3, TXT → EPUB и CBZ → AZW3 на синтетических данных. Пропустите эту команду, если отключили конвертер. После изменения настроек выполните `/etc/init.d/kindlebot restart`.

Первый тест доставки сделайте с небольшой книгой без DRM. Отправьте EPUB в KOReader, затем тот же файл через «Авто» в штатную папку. Проверьте оба файла на устройстве. После этого отдельно проверьте Amazon и сообщения от почтового сервера. Для остановки используйте `/etc/init.d/kindlebot stop`.

## Большие тома манги

Обычный [Telegram Bot API](https://core.telegram.org/bots/api#getfile) позволяет боту скачать до 20 МБ. Предусмотрено два варианта для больших файлов.

**Папка на NanoPi.** Положите законченную книгу в `/mnt/storage/kindlebot/inbox`, выберите маршрут и отправьте `/inbox`. Нажатие на имя сразу ставит копию в очередь. Исходник в inbox остаётся. Символические ссылки и вложенные папки игнорируются. При передаче по сети можно сначала загрузить под расширением .part и переименовать по окончании.

**Прямо в Telegram.** На том же NanoPi можно запустить [локальный Bot API](https://github.com/tdlib/telegram-bot-api) в режиме `--local`. Понадобятся дополнительные ресурсы и собственные [api_id и api_hash](https://core.telegram.org/api/obtaining_api_id). Пример использует сторонний [контейнер aiogram](https://github.com/aiogram/telegram-bot-api). Сначала проверьте наличие сборки для ARM64. Храните каталог кэша отдельно от конфигурации бота. Не публикуйте порт 8081 в локальную сеть или интернет.

```sh
docker pull aiogram/telegram-bot-api:latest
mkdir -p /mnt/storage/telegram-api
chown 101:101 /mnt/storage/telegram-api
chmod 700 /mnt/storage/telegram-api
umask 077
vi /etc/kindlebot/telegram.env
```

Содержимое `telegram.env` с вашими значениями

```ini
TELEGRAM_API_ID=12345
TELEGRAM_API_HASH=replace_this_value
TELEGRAM_LOCAL=1
```

Запуск и переход с облачного API. Выполняйте `logout-cloud` только при переходе и при ещё не заданном `local_api_dir`. После успешного выхода Telegram временно ограничивает обратный вход на облачный сервер.

```sh
docker run -d --name kindle-telegram --restart unless-stopped \
    -p 127.0.0.1:8081:8081 --env-file /etc/kindlebot/telegram.env \
    -v /mnt/storage/telegram-api:/var/lib/telegram-bot-api \
    aiogram/telegram-bot-api:latest
docker logs --tail 10 kindle-telegram
cd /opt/kindlebot
/etc/init.d/kindlebot stop
python3 -m kindlebot logout-cloud
vi /etc/kindlebot/config.json
```

Задайте `"local_api_dir": "/mnt/storage/telegram-api"`, выполните `python3 -m kindlebot check` и `/etc/init.d/kindlebot start`. Бот читает файлы напрямую из смонтированного каталога API. Следите за местом на диске, у сервера Telegram есть свой кэш. Ограничения SMTP остаются в силе.

## Данные и обслуживание

- `data_dir/queue.sqlite` хранит настройки, адреса, историю имён и статусов. `data_dir/jobs` содержит ожидающие и неудачные задания. После успешной передачи или отмены бот удаляет свою копию. Данные в Telegram, облаке Amazon, inbox и кэше API управляются отдельно.
- `max_local_mb` ограничивает размер входного файла и результата конвертации (по умолчанию 500 МиБ). `max_queue_mb` ограничивает сумму исходников в очереди (2048 МиБ). Временные файлы конвертера, кэш готовых книг и внешние сервисы требуют дополнительного места.
- После перезапуска незавершённая передача SSH повторяется с проверкой хеша. Если прервалась отправка письма, задание получает статус ошибки. Проверьте почту перед ручным повтором, чтобы избежать дубля.
- Отправляйте книги только из доверенных источников. Бот работает на маршрутизаторе с доступом к Docker и SSH. Telegram-боты не обеспечивают сквозное шифрование. Не давайте доступ посторонним. Защитите резервные копии конфигурации и ключей.
- Локальные тесты из корня проекта запускаются командой `python3 -m unittest discover -s tests -v`. Для теста записи нужна POSIX-оболочка с `sha256sum`. Внешние службы имитируются. Физический ридер, сеть и реальный Docker проверяются при развёртывании.

## Справочные материалы

[Пакеты OpenWrt 25.12](https://downloads.openwrt.org/releases/packages-25.12/aarch64_generic/packages/) · [Прошивка NanoPi R3S](https://firmware-selector.openwrt.org/?id=friendlyarm_nanopi-r3s&target=rockchip%2Farmv8&version=25.12.0) · [Calibre для Debian ARM64](https://packages.debian.org/trixie/calibre-bin) · [Форматы и параметры ebook-convert](https://manual.calibre-ebook.com/generated/en/ebook-convert.html) · [KOReader](https://github.com/koreader/koreader) · [SSH в KOReader](https://github.com/koreader/koreader/tree/master/plugins/SSH.koplugin) · [Jobman](https://kindlemodding.org/jailbreaking/whats-next/jailbreaking-manager/) · [Одобренные отправители Amazon](https://digprjsurvey.amazon.com/csad/help/node/GX9XLEVV8G4DB28H)
