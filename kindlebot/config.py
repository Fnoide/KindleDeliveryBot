import json
import re
from pathlib import Path, PurePosixPath

MIB = 1024 * 1024


def address(value):
    return len(value) <= 100 and re.fullmatch(r"[a-zA-Z0-9._+-]+@kindle\.com", value, re.I)


def identifier(value):
    return bool(re.fullmatch(r"[a-zA-Z0-9_-]{1,20}", value))


def load(path):
    cfg = json.loads(Path(path).read_text(encoding="utf-8-sig"))
    users = cfg["allowed_users"]
    if not users or any(type(uid) is not int or uid <= 0 for uid in users):
        raise ValueError("Нужны числовые Telegram ID.")
    if "REPLACE_ME" in cfg["telegram_token"]:
        raise ValueError("Замените токен и allowed_users в config.json.")
    if cfg.get("local_api_dir"):
        cache = Path(cfg["local_api_dir"])
        if not cache.is_absolute() or not cache.is_dir():
            raise ValueError("Проверьте local_api_dir.")
    root = Path(cfg["data_dir"])
    if not root.is_absolute() or not root.is_dir() or "," in str(root):
        raise ValueError("Создайте data_dir на постоянном накопителе. Проверьте монтирование.")
    if not cfg.get("devices") and not cfg.get("smtp"):
        raise ValueError("Настройте хотя бы один способ доставки.")
    for key, dev in cfg.get("devices", {}).items():
        if not identifier(key) or not dev["folders"] or not 1 <= len(dev["label"]) <= 64:
            raise ValueError("Неверный профиль устройства.")
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]*", dev["host"]) or not identifier(dev["user"]):
            raise ValueError("Проверьте host и user.")
        if not 0 < dev["port"] < 65536:
            raise ValueError("Неверный порт SSH.")
        for field in ("key", "known_hosts"):
            if not Path(dev[field]).is_absolute() or not Path(dev[field]).is_file():
                raise ValueError("Проверьте файл SSH " + field)
        for tag, folder in dev["folders"].items():
            p = PurePosixPath(folder["path"])
            if (not identifier(tag) or folder["reader"] not in ("stock", "ko")
                    or PurePosixPath("/mnt/us") not in p.parents or ".." in p.parts
                    or len(str(p)) > 240 or any(not c.isprintable() for c in str(p))):
                raise ValueError("Проверьте папку Kindle и тип читалки.")
    smtp = cfg.get("smtp")
    if smtp:
        if smtp["security"] not in ("ssl", "starttls") or any(
                not address(a) for a in smtp.get("accounts", [])):
            raise ValueError("Проверьте режим SMTP и адреса @kindle.com.")
        for field in ("host", "user", "password", "sender", "port", "max_attachment_mb"):
            if not smtp.get(field) or smtp[field] == "REPLACE_ME":
                raise ValueError("Заполните SMTP или укажите smtp = null.")
    for field in ("max_queue_mb", "max_local_mb"):
        if type(cfg[field]) is not int or cfg[field] < 1:
            raise ValueError(field)
    return cfg


def destination(cfg, choice):
    if "email" in choice:
        if not cfg.get("smtp") or not address(choice["email"]):
            raise ValueError("SMTP отключён или адрес недействителен.")
        return {"reader": "amazon", "email": choice["email"], "label": choice["email"]}
    dev = cfg["devices"][choice["device"]]
    folder = dev["folders"][choice["folder"]]
    return dict(folder, device=choice["device"], label=dev["label"] + " → " + folder["path"])
