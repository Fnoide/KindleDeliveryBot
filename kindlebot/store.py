import hashlib
import json
import os
import shutil
import sqlite3
import time
from pathlib import Path

from .books import InvalidBook, filename, plan
from .config import MIB, destination

STATUS = {"pending": "⏳ В очереди", "busy": "⚙ В работе", "failed": "⚠ Ошибка",
          "sent": "✉ Принято SMTP", "done": "✅ На Kindle", "cancelled": "Отменено"}


def inbox_files(root):
    for p in (root / "inbox").iterdir():
        if p.is_symlink() or not p.is_file():
            continue
        try:
            filename(p.name)
        except InvalidBook:
            continue
        info = p.stat()
        key = hashlib.sha256(f"{p.name}:{info.st_size}:{info.st_mtime_ns}".encode()).hexdigest()[:20]
        yield key, p


class Store:
    def __init__(self, cfg):
        self.cfg = cfg
        self.root = Path(cfg["data_dir"])
        self.files = self.root / "jobs"
        self.files.mkdir(exist_ok=True)
        (self.root / "inbox").mkdir(exist_ok=True)
        self.db = sqlite3.connect(self.root / "queue.sqlite", timeout=15)
        self.db.row_factory = sqlite3.Row
        self.db.executescript("""
            CREATE TABLE IF NOT EXISTS prefs(uid INTEGER PRIMARY KEY, prefs TEXT NOT NULL);
            CREATE TABLE IF NOT EXISTS jobs(
                id INTEGER PRIMARY KEY AUTOINCREMENT, uid INTEGER NOT NULL,
                event INTEGER UNIQUE, dest TEXT NOT NULL, mode TEXT NOT NULL,
                source TEXT NOT NULL, output TEXT NOT NULL, size INTEGER NOT NULL,
                state TEXT DEFAULT 'pending', attempts INTEGER DEFAULT 0,
                due REAL DEFAULT 0, error TEXT DEFAULT '', created REAL NOT NULL
            );
            CREATE TABLE IF NOT EXISTS cursor(id INTEGER PRIMARY KEY, value INTEGER);
        """)

    def recover(self):
        with self.db:
            self.db.execute("""UPDATE jobs SET state='failed',
                error='Прервано перезапуском. Проверьте доставку перед повтором.'
                WHERE state='busy' AND dest LIKE '%"email":%'""")
            self.db.execute("UPDATE jobs SET state='pending' WHERE state='busy'")
        keep = {str(r[0]) for r in self.db.execute(
            "SELECT id FROM jobs WHERE state IN ('pending','busy','failed')")}
        for path in self.files.iterdir():
            if path.name.isdecimal() and path.name not in keep:
                shutil.rmtree(path, ignore_errors=True)

    def offset(self):
        row = self.db.execute("SELECT value FROM cursor WHERE id=1").fetchone()
        return row[0] if row else 0

    def advance(self, value):
        with self.db:
            self.db.execute("INSERT OR REPLACE INTO cursor VALUES(1,?)", (value,))

    def prefs(self, uid):
        row = self.db.execute("SELECT prefs FROM prefs WHERE uid=?", (uid,)).fetchone()
        return json.loads(row[0]) if row else {"favorites": {}}

    def save(self, uid, prefs):
        with self.db:
            self.db.execute("INSERT OR REPLACE INTO prefs VALUES(?,?)", (uid, json.dumps(prefs)))

    def enqueue(self, uid, event, choice, name, size, write):
        old = self.db.execute("SELECT id FROM jobs WHERE event=?", (event,)).fetchone()
        if old:
            return old[0]
        dest = destination(self.cfg, choice)
        mode = choice["mode"]
        name = filename(name)
        output = plan(name, dest["reader"], mode)
        if not 0 < size <= self.cfg["max_local_mb"] * MIB:
            raise InvalidBook("Пустой файл или превышен max_local_mb.")
        if name != output and not self.cfg.get("converter_image"):
            raise InvalidBook("Конвертер отключён. Выберите «Без конвертации».")
        used = self.db.execute("SELECT coalesce(sum(size),0) FROM jobs WHERE state IN "
                               "('pending','failed','busy')").fetchone()[0]
        if used + size > self.cfg["max_queue_mb"] * MIB or shutil.disk_usage(self.root).free < size + 64*MIB:
            raise InvalidBook("Недостаточно места в очереди. Отмените старые задания через /queue.")
        # Only the polling thread enqueues. Copy outside the database write lock.
        staging = self.files / ".upload"
        try:
            write(staging)
            if staging.stat().st_size != size:
                raise InvalidBook("Размер файла изменился, попробуйте ещё раз.")
            with self.db:
                ident = self.db.execute(
                    "INSERT INTO jobs(uid,event,dest,mode,source,output,size,created) VALUES(?,?,?,?,?,?,?,?)",
                    (uid, event, json.dumps(dest), mode, name, output, size, time.time())).lastrowid
                folder = self.files / str(ident)
                folder.mkdir(exist_ok=True)
                os.replace(staging, folder / "source")
            return ident
        finally:
            staging.unlink(missing_ok=True)

    def recent(self, uid, page=0):
        return self.db.execute("""SELECT * FROM jobs WHERE uid=?
            ORDER BY state IN ('pending','busy','failed') DESC, id DESC LIMIT 6 OFFSET ?""",
                               (uid, page * 5)).fetchall()

    def change(self, uid, ident, cancel):
        with self.db:
            row = self.db.execute("UPDATE jobs SET state=?,attempts=0,due=0,error='' "
                                  "WHERE uid=? AND id=? AND state IN ('failed','pending')",
                                  ("cancelled" if cancel else "pending", uid, ident))
        if row.rowcount and cancel:
            shutil.rmtree(self.files / str(ident), ignore_errors=True)
        return bool(row.rowcount)

    def claim(self):
        with self.db:
            row = self.db.execute("""UPDATE jobs SET state='busy',attempts=attempts+1 WHERE id=(
                SELECT id FROM jobs WHERE state='pending' AND due<=? ORDER BY id LIMIT 1)
                RETURNING *""", (time.time(),)).fetchone()
        return row

    def finish(self, ident, state, error="", delay=0):
        with self.db:
            self.db.execute("UPDATE jobs SET state=?,error=?,due=? WHERE id=?",
                            (state, error, time.time() + delay, ident))
        if state in ("done", "sent"):
            shutil.rmtree(self.files / str(ident), ignore_errors=True)
