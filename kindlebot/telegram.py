import json
import http.client
import re
import shutil
import urllib.error
import urllib.request
from pathlib import Path, PurePosixPath

from .books import MAX_FILE, InvalidBook, check_size


class TelegramError(Exception):
    """Keep token-bearing URLs out of error messages."""


class Telegram:
    def __init__(self, token, local_dir=None):
        if not re.fullmatch(r"[0-9]+:[A-Za-z0-9_-]+", token):
            raise ValueError("Укажите токен BotFather в config.json.")
        self.local_dir = Path(local_dir).resolve() if local_dir else None
        server = "http://127.0.0.1:8081" if local_dir else "https://api.telegram.org"
        self.base = server + "/bot" + token + "/"
        self.files = "https://api.telegram.org/file/bot" + token + "/"

    def call(self, method, **params):
        req = urllib.request.Request(self.base + method, json.dumps(params).encode(),
                                     {"Content-Type": "application/json"})
        try:
            timeout = {"getUpdates": 50, "getFile": 600 if self.local_dir else 30}.get(method, 15)
            with urllib.request.urlopen(req, timeout=timeout) as response:
                data = json.load(response)
            if data.get("ok"):
                return data["result"]
            raise TelegramError(f"{method} ({data.get('error_code')})")
        except urllib.error.HTTPError as error:
            if method == "getFile" and error.code == 400:
                raise InvalidBook("Telegram не выдал файл. Проверьте размер и отправьте заново.") from None
            raise TelegramError(f"{method} (HTTP {error.code})") from None
        except (OSError, ValueError, KeyError, http.client.HTTPException) as error:
            raise TelegramError(f"{method} ({type(error).__name__})") from None

    def updates(self, offset):
        return self.call("getUpdates", offset=offset, timeout=30, limit=10,
                         allowed_updates=["message", "callback_query"])

    def send(self, chat, text, rows=()):
        args = {}
        if rows:
            args["reply_markup"] = {"inline_keyboard": [
                [{"text": title, "callback_data": value} for title, value in row] for row in rows
            ]}
        self.call("sendMessage", chat_id=chat, text=text, **args)

    def download(self, doc, target):
        if not self.local_dir:
            check_size(doc.get("file_size"))
        info = self.call("getFile", file_id=doc["file_id"])
        expected = info.get("file_size", doc.get("file_size"))
        if not self.local_dir:
            check_size(expected)
        try:
            if self.local_dir:
                relative = PurePosixPath(info["file_path"]).relative_to("/var/lib/telegram-bot-api")
                path = (self.local_dir / str(relative)).resolve()
                if not path.is_relative_to(self.local_dir) or not path.is_file():
                    raise TelegramError("getFile (неверный путь локального сервера)")
                shutil.copyfile(path, target)
            else:
                with urllib.request.urlopen(self.files + info["file_path"], timeout=90) as response:
                    data = response.read(MAX_FILE + 1)
                check_size(len(data))
                target.write_bytes(data)
        except (OSError, KeyError, http.client.HTTPException) as error:
            raise TelegramError(f"download ({type(error).__name__})") from None
        if expected is not None and target.stat().st_size != expected:
            raise TelegramError("download (неполный файл)")
