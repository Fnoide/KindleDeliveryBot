import argparse
import logging
import os
import tempfile
import threading
import time
import struct
import zipfile
import zlib
from pathlib import Path

from .bot import Bot
from .config import load
from .store import Store
from .telegram import Telegram, TelegramError
from .transfer import convert, worker

log = logging.getLogger("kindlebot")


def sample_comic(path):
    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data))
    header = chunk(b"IHDR", struct.pack(">IIBBBBB", 800, 600, 8, 0, 0, 0, 0))
    rows = (b"\x00" + bytes(range(200)) * 4) * 600
    with zipfile.ZipFile(path, "w") as archive:
        archive.writestr("001.png", b"\x89PNG\r\n\x1a\n" + header +
                         chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def run(cfg, api):
    store = Store(cfg)
    store.recover()
    bot = Bot(store, api)
    thread = threading.Thread(target=worker, args=(cfg, api), daemon=True)
    thread.start()
    offset = store.offset()
    log.info("KindleDeliveryBot started")
    while thread.is_alive():
        try:
            updates = api.updates(offset)
        except TelegramError as exc:
            log.warning("Polling: %s", exc)
            time.sleep(8)
            continue
        for update in updates:
            try:
                bot.handle(update)
            except Exception as exc:
                # A failed notification can follow a committed job. Do not send it twice.
                log.error("Update %s: %s", update["update_id"], type(exc).__name__)
                msg = update.get("message") or update.get("callback_query", {}).get("message", {})
                uid = msg.get("chat", {}).get("id")
                if uid in cfg["allowed_users"]:
                    try:
                        api.send(uid, "Не удалось выполнить запрос. Проверьте /queue перед повтором.")
                    except TelegramError:
                        pass
            offset = update["update_id"] + 1
            store.advance(offset)
    raise RuntimeError("Delivery worker stopped")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--config", default="/etc/kindlebot/config.json")
    parser.add_argument("action", choices=["run", "check", "test-converter", "logout-cloud"], default="run", nargs="?")
    args = parser.parse_args()
    os.umask(0o077)
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(message)s")
    cfg = load(args.config)
    api = Telegram(cfg["telegram_token"], cfg.get("local_api_dir"))
    if args.action == "check":
        Store(cfg).db.close()
        print("Telegram @" + api.call("getMe")["username"])
        if api.call("getWebhookInfo").get("url"):
            raise SystemExit("Для этого бота активен webhook. Нужен отдельный бот без webhook.")
        print("Настройки и SQLite доступны.")
    elif args.action == "logout-cloud":
        if cfg.get("local_api_dir"):
            raise SystemExit("Сначала отключите local_api_dir.")
        print(api.call("logOut"))
    elif args.action == "test-converter":
        for src, ext in (("txt", "azw3"), ("txt", "epub"), ("cbz", "azw3")):
            with tempfile.TemporaryDirectory(dir=cfg["data_dir"]) as temp:
                path = Path(temp)
                if src == "cbz":
                    sample_comic(path / "source")
                else:
                    (path / "source").write_text("Тестовая книга\n\nKindle Delivery", encoding="utf-8")
                job = {"source": "Проверка." + src, "output": "Проверка." + ext,
                       "mode": "manga" if src == "cbz" else ext}
                result = convert(cfg, job, path, diagnostics=True)
                with result.open("rb") as stream:
                    header = stream.read(80)
                if (ext == "epub" and not header.startswith(b"PK")) or (
                        ext == "azw3" and header[60:68] != b"BOOKMOBI"):
                    raise SystemExit("Неверная сигнатура " + ext)
                print(src, "->", ext, result.stat().st_size, "bytes")
    else:
        run(cfg, api)


if __name__ == "__main__":
    main()
