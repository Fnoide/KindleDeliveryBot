import json
import secrets
import shutil

from .books import MODES, InvalidBook, check_size, filename
from .config import address, destination
from .store import STATUS, inbox_files
from .telegram import TelegramError

HOME = [("🏠 В начало", "home")]


def pages(rows, prefix, page, more):
    nav = []
    if page:
        nav.append(("←", f"{prefix}:{page-1}"))
    if more:
        nav.append(("→", f"{prefix}:{page+1}"))
    if nav:
        rows.append(nav)


class Bot:
    def __init__(self, store, api):
        self.store, self.cfg, self.api = store, store.cfg, api

    def handle(self, update):
        cb = update.get("callback_query", {})
        msg = cb.get("message", update.get("message", {}))
        uid = (cb or msg).get("from", {}).get("id")
        chat = msg.get("chat", {})
        if chat.get("type") != "private" or uid != chat.get("id"):
            return
        if uid not in self.cfg["allowed_users"]:
            if msg.get("text") == "/id":
                self.api.send(uid, f"Ваш Telegram ID — {uid}")
            return
        if cb:
            try:
                self.api.call("answerCallbackQuery", callback_query_id=cb["id"])
            except TelegramError:
                pass
        prefs = self.store.prefs(uid)
        self.uid, self.prefs = uid, prefs
        self.event = update["update_id"]
        try:
            if cb:
                self.click(cb["data"])
            elif "document" in msg:
                self.document(msg["document"])
            else:
                self.message(msg.get("text", "").strip())
        except InvalidBook as exc:
            self.send(str(exc), [HOME])
        except (KeyError, ValueError, IndexError):
            self.send("Этот выбор устарел. Откройте /start и выберите заново.", [HOME])

    def send(self, text, rows=()):
        self.store.save(self.uid, self.prefs)
        self.api.send(self.uid, text, rows)

    def home(self):
        self.prefs.pop("choice", None)
        self.prefs.pop("email_input", None)
        rows = []
        for key, choice in self.prefs["favorites"].items():
            try:
                label = destination(self.cfg, choice)["label"] + " · " + MODES[choice["mode"]]
            except (KeyError, ValueError):
                label = "Профиль недоступен"
            rows.append([("⭐ " + label, "fav:" + key), ("✕", "unfav:" + key)])
        for key, dev in self.cfg.get("devices", {}).items():
            rows.append([("📶 " + dev["label"], "dev:" + key)])
        if self.cfg.get("smtp"):
            rows.append([("✉ Через Amazon", "cloud")])
        rows += [[("📋 Очередь", "queue:0"), ("Справка", "help")]]
        self.send("Куда отправить книгу?\n⭐ — сохранённые настройки. ✕ удаляет их из избранного.", rows)

    def modes(self, choice):
        self.prefs.pop("email_input", None)
        nonce = secrets.token_hex(4)
        self.prefs["nonce"] = nonce
        self.prefs["choice"] = choice
        dest = destination(self.cfg, choice)
        reader = dest["reader"]
        options = ["auto", "keep"]
        if reader == "stock":
            options.append("azw3")
        else:
            options.append("epub")
        options.append("manga")
        rows = [[(MODES[m], "mode:" + nonce + ":" + m)] for m in options]
        target = "AZW3" if reader == "stock" else "EPUB"
        self.send(f"{dest['label']}\n\n«Авто» сохранит совместимые файлы, остальные переведёт в {target}."
                  "\n«Манга» разделит развороты CBZ, CBR и CB7 справа налево.", rows + [HOME])

    def ready(self):
        choice = self.prefs["choice"]
        dest = destination(self.cfg, choice)
        self.prefs.pop("email_input", None)
        rows = [[("📂 Из inbox", "inbox:0")]]
        if choice not in self.prefs["favorites"].values():
            rows.append([("⭐ В избранное", "save:" + self.prefs["nonce"])])
        limit = self.cfg["max_local_mb"] if self.cfg.get("local_api_dir") else 20
        self.send(f"{dest['label']} · {MODES[choice['mode']]}\n\n"
                  "Прикрепите книгу как файл. Можно отправить несколько подряд. "
                  f"Лимит чата — {limit} МБ. Для загрузки с NanoPi есть /inbox.",
                  rows + [[("📋 Очередь", "queue:0")], HOME])

    def message(self, text):
        if text in ("/start", "/send", "/cancel"):
            self.home()
        elif text == "/id":
            self.send(f"Ваш Telegram ID — {self.uid}")
        elif text == "/queue":
            self.queue(0)
        elif text == "/inbox":
            self.inbox(0)
        elif text == "/help":
            self.send("1. /start — выберите устройство и папку либо адрес Amazon.\n"
                      "2. Выберите режим. Сохраните маршрут кнопкой ⭐.\n"
                      "3. Отправьте документ или выберите /inbox для больших книг.\n"
                      "4. /queue — статус, повтор или отмена.\n\n"
                      "Wi-Fi требует SSH на ридере. Спящий Kindle дождётся подключения.\n"
                      "Amazon принимает письмо только от одобренного отправителя. "
                      "Папку выбирает Amazon. Пароли в чат отправлять не нужно.", [HOME])
        elif self.prefs.get("email_input"):
            if not address(text):
                self.send("Нужен адрес вида name@kindle.com.", [HOME])
            else:
                self.modes({"email": text})
        else:
            self.send("Выберите /start или пришлите книгу документом.", [HOME])

    def click(self, data):
        op, *args = data.split(":")
        if op == "home":
            return self.home()
        if op == "help":
            return self.message("/help")
        if op == "dev":
            dev = self.cfg["devices"][args[0]]
            self.prefs.pop("choice", None)
            self.prefs.pop("email_input", None)
            rows = []
            for key, folder in dev["folders"].items():
                reader = "KOReader" if folder["reader"] == "ko" else "Kindle"
                rows.append([(reader + " · " + folder["path"], f"dir:{args[0]}:{key}")])
            self.send("Выберите папку на " + dev["label"], rows + [HOME])
        elif op == "dir":
            self.modes({"device": args[0], "folder": args[1]})
        elif op == "cloud":
            self.prefs.pop("choice", None)
            self.prefs["email_input"] = True
            rows = [[(a, "addr:" + str(i))] for i, a in enumerate(self.cfg["smtp"].get("accounts", []))]
            self.send("Выберите адрес или введите свой @kindle.com. "
                      "Книга попадёт в библиотеку Amazon без выбора папки.", rows + [HOME])
        elif op == "addr":
            self.modes({"email": self.cfg["smtp"]["accounts"][int(args[0])]})
        elif op == "mode" and args[0] == self.prefs["nonce"] and args[1] in MODES:
            self.prefs["choice"]["mode"] = args[1]
            self.prefs["nonce"] = secrets.token_hex(4)
            self.ready()
        elif op == "save" and args[0] == self.prefs["nonce"]:
            favs = self.prefs["favorites"]
            choice = self.prefs["choice"]
            if choice not in favs.values():
                if len(favs) >= 12:
                    return self.send("В избранном уже 12 маршрутов. Удалите один через /start.", [HOME])
                favs[secrets.token_hex(4)] = choice.copy()
            self.send("⭐ Маршрут сохранён. Можно прислать книгу.", [HOME])
        elif op == "fav":
            self.prefs["choice"] = self.prefs["favorites"][args[0]].copy()
            self.prefs["nonce"] = secrets.token_hex(4)
            self.ready()
        elif op == "unfav":
            self.prefs["favorites"].pop(args[0], None)
            self.home()
        elif op == "queue":
            self.queue(int(args[0]))
        elif op in ("retry", "stop"):
            if self.store.change(self.uid, int(args[0]), op == "stop"):
                self.queue(0)
            else:
                self.send("Задание уже обрабатывается или завершено. Проверьте /queue.")
        elif op == "inbox":
            self.inbox(int(args[0]))
        elif op == "pick" and args[0] == self.prefs["nonce"]:
            for key, path in inbox_files(self.store.root):
                if key == args[1]:
                    return self.accept(path.name, path.stat().st_size, lambda p: shutil.copyfile(path, p))
            self.send("Файл изменился или удалён. Откройте /inbox заново.")
        else:
            raise ValueError("stale")

    def selection(self):
        choice = self.prefs.get("choice", {})
        if "mode" not in choice:
            raise InvalidBook("Сначала выберите получателя и формат через /start.")
        return choice

    def inbox(self, page):
        choice = self.selection()
        files = sorted(inbox_files(self.store.root), key=lambda x: x[1].name.casefold())
        rows = [[(path.name[:60], "pick:" + self.prefs["nonce"] + ":" + key)]
                for key, path in files[page*8:page*8+8]]
        pages(rows, "inbox", page, len(files) > page*8+8)
        text = "Выберите файл для отправки" if files else "Папка inbox на NanoPi пуста."
        self.send(text + "\n" + destination(self.cfg, choice)["label"] + " · " + MODES[choice["mode"]],
                  rows + [HOME])

    def document(self, doc):
        self.selection()
        filename(doc.get("file_name"))
        if not self.cfg.get("local_api_dir"):
            check_size(doc.get("file_size"))
        size = doc.get("file_size") or self.api.call("getFile", file_id=doc["file_id"])["file_size"]
        self.accept(doc["file_name"], size, lambda path: self.api.download(doc, path))

    def accept(self, name, size, write):
        choice = self.selection()
        ident = self.store.enqueue(self.uid, self.event, choice, name, size, write)
        self.send(f"В очереди #{ident} · {filename(name)}\n{destination(self.cfg, choice)['label']}"
                  f" · {MODES[choice['mode']]}\nМожно отправить ещё книгу.", [[("📋 Очередь", "queue:0")], HOME])

    def queue(self, page):
        jobs = self.store.recent(self.uid, page)
        lines, rows = [], []
        for job in jobs[:5]:
            ident = job["id"]
            lines.append(f"#{ident} · {STATUS[job['state']]} · {job['output']}\n"
                         f"{json.loads(job['dest'])['label']}\n{job['error']}".strip())
            if job["state"] in ("failed", "pending"):
                rows.append([(f"↻ Повторить #{ident}", f"retry:{ident}"), (f"Отменить #{ident}", f"stop:{ident}")])
        pages(rows, "queue", page, len(jobs) > 5)
        self.send("\n\n".join(lines) or "Заданий пока нет.", rows + [[("Обновить", f"queue:{page}")], HOME])
