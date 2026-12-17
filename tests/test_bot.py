import hashlib
import io
import json
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

from kindlebot.books import MAX_FILE, InvalidBook, filename, plan
from kindlebot.bot import Bot
from kindlebot.config import load
from kindlebot.store import Store
from kindlebot.telegram import Telegram, TelegramError
from kindlebot.transfer import Offline, convert, process, remote_script

ROOT = Path(__file__).resolve().parents[1]


class Harness(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        cfg = json.loads((ROOT / "config.example.json").read_text(encoding="utf-8"))
        cfg.update(data_dir=tmp.name, allowed_users=[51, 52], telegram_token="1:dummy")
        cfg["smtp"]["password"] = "dummy"
        key = self.root / "key"
        key.touch()
        cfg["devices"]["pw12"].update(key=str(key), known_hosts=str(key))
        self.config_path = self.root / "config.json"
        self.config_path.write_text(json.dumps(cfg))
        self.cfg = load(self.config_path)
        self.store = Store(self.cfg)
        self.addCleanup(self.store.db.close)
        self.api = Mock()
        self.api.download.side_effect = lambda doc, path: path.write_bytes(b"book")
        self.bot = Bot(self.store, self.api)
        self.event = 0

    def send(self, value, uid=51, kind="private"):
        self.event += 1
        msg = {"chat": {"id": uid, "type": kind}, "from": {"id": uid}}
        update = {"update_id": self.event}
        if isinstance(value, dict):
            msg["document"] = value
        elif value.startswith("!"):
            update["callback_query"] = {"from": msg["from"], "message": msg,
                                        "data": value[1:], "id": "test"}
        else:
            msg["text"] = value
        if not update.get("callback_query"):
            update["message"] = msg
        self.bot.handle(update)
        return update

    def click(self, prefix):
        rows = self.api.send.call_args.args[2]
        data = next(d for row in rows for label, d in row if label.startswith(prefix))
        self.send("!" + data)

    def upload(self, name="Книга.epub", size=4):
        return self.send({"file_name": name, "file_id": "id", "file_size": size})

    def wifi(self, folder="books", mode="Авто"):
        self.send("/start")
        self.click("📶")
        self.send("!dir:pw12:" + folder)
        self.click(mode)

    def cloud(self):
        self.send("/start")
        self.click("✉")
        self.send("someone@kindle.com")
        self.click("Авто")

    def test_select_and_remember(self):
        self.wifi()
        self.click("⭐")
        self.send("/start")
        self.click("⭐")
        update = self.upload()
        self.bot.handle(update)
        self.assertEqual(len(self.store.recent(51)), 1)
        job = self.store.claim()
        self.assertEqual(job["output"], "Книга.azw3")
        self.assertEqual(json.loads(job["dest"])["path"], "/mnt/us/documents/Books")
        self.assertEqual(self.api.download.call_count, 1)
        self.send("/start")
        self.click("✕")
        self.assertFalse(self.store.prefs(51)["favorites"])

    def test_access(self):
        self.send("/start", 777)
        self.send("/start", 51, "group")
        self.api.send.assert_not_called()
        self.wifi()
        self.upload()
        self.assertFalse(self.store.change(52, 1, True))
        self.assertEqual(self.store.recent(52), [])
        self.assertEqual(self.store.prefs(52), {"favorites": {}})

    def test_input_validation(self):
        self.wifi()
        self.upload("run.sh")
        self.upload(size=MAX_FILE+1)
        self.api.download.assert_not_called()
        self.assertNotIn("/", filename("../../hello.epub"))
        self.assertLess(len(filename("ы" * 400 + ".pdf").encode()), 200)
        self.assertFalse(filename("-f.epub").startswith("-"))
        self.upload(size=9)
        self.assertFalse(self.store.recent(51))
        self.assertFalse((self.store.files / ".upload").exists())

    def test_cloud(self):
        self.cloud()
        self.upload()
        job = self.store.claim()
        with patch("kindlebot.transfer.smtplib.SMTP_SSL") as smtp:
            process(self.store, self.api, job)
            msg = smtp.return_value.send_message.call_args.args[0]
            self.assertEqual(msg["To"], "someone@kindle.com")
            attach = next(msg.iter_attachments())
            self.assertEqual(attach.get_filename(), "Книга.epub")
            self.assertEqual(attach.get_payload(decode=True), b"book")
            smtp.return_value.login.assert_called_once()
        self.assertEqual(self.store.recent(51)[0]["state"], "sent")
        self.assertFalse((self.store.files / "1").exists())

    def test_email_failure(self):
        self.cloud()
        self.upload()
        with patch("kindlebot.transfer.smtplib.SMTP_SSL", side_effect=TimeoutError()):
            process(self.store, self.api, self.store.claim())
        self.assertEqual(self.store.recent(51)[0]["state"], "failed")
        self.assertIsNone(self.store.claim())

    def test_starttls(self):
        self.cfg["smtp"]["security"] = "starttls"
        self.cloud()
        self.upload()
        with patch("kindlebot.transfer.smtplib.SMTP") as smtp:
            process(self.store, self.api, self.store.claim())
            self.assertEqual([x[0] for x in smtp.return_value.method_calls],
                             ["starttls", "login", "send_message"])

    def test_cloud_download(self):
        tg = Telegram("1:dummy")
        target = self.root / "download"
        with patch("kindlebot.telegram.urllib.request.urlopen", side_effect=[
                io.BytesIO(b'{"ok":true,"result":{"file_path":"documents/file.pdf","file_size":4}}'),
                io.BytesIO(b"book")]) as request:
            tg.download({"file_id": "id", "file_size": 4}, target)
            self.assertEqual(target.read_bytes(), b"book")
            self.assertTrue(request.call_args.args[0].endswith("/documents/file.pdf"))

    def test_truncated_download(self):
        tg = Telegram("1:dummy")
        tg.call = Mock(return_value={"file_path": "documents/file.pdf", "file_size": 4})
        with patch("kindlebot.telegram.urllib.request.urlopen", return_value=io.BytesIO(b"bad")):
            with self.assertRaises(TelegramError):
                tg.download({"file_id": "id"}, self.root / "download")

    def test_restart(self):
        self.cloud()
        self.upload()
        self.store.claim()
        self.wifi("ko")
        self.upload()
        self.store.claim()
        self.store.recover()
        self.assertEqual(self.store.claim()["id"], 2)
        self.assertIsNone(self.store.claim())
        self.assertEqual(self.store.recent(51)[1]["state"], "failed")

    def test_offline(self):
        self.wifi("ko")
        self.upload()
        with patch("kindlebot.transfer.push", side_effect=[Offline("offline"), None]) as push:
            process(self.store, self.api, self.store.claim())
            self.assertIsNone(self.store.claim())
            self.send("/queue")
            self.click("↻")
            process(self.store, self.api, self.store.claim())
            self.assertEqual(push.call_count, 2)
        self.assertEqual(self.store.recent(51)[0]["state"], "done")

    def test_inbox(self):
        self.wifi("manga", "Манга")
        path = self.root / "inbox" / "vol.cbz"
        path.write_bytes(b"zip")
        self.send("/inbox")
        self.click("vol")
        job = self.store.recent(51)[0]
        self.assertEqual(job["output"], "vol.epub")
        self.send("/queue")
        self.click("Отменить")
        self.assertIsNone(self.store.claim())
        self.assertTrue(path.exists())
        self.assertFalse((self.store.files / "1").exists())

    def test_converter_command_and_cache(self):
        self.wifi("books", "Манга")
        self.upload("том.cbr")
        job = self.store.claim()
        folder = self.store.files / "1"

        def fake(args, **kw):
            self.assertIn("--network=none", args)
            self.assertIn("--right2left", args)
            self.assertIn("/input.cbr", args)
            self.assertNotIn(self.cfg["telegram_token"], str(args))
            mount = next(arg for arg in args if arg.endswith(",dst=/work"))
            (Path(mount.split(",")[1][4:]) / "book.azw3").write_bytes(b"converted")
            return subprocess.CompletedProcess(args, 0)
        with patch("kindlebot.transfer.subprocess.run", side_effect=fake) as run:
            self.assertEqual(convert(self.cfg, job, folder).read_bytes(), b"converted")
            convert(self.cfg, job, folder)
            self.assertEqual(run.call_count, 1)

    def test_local_api(self):
        cache = self.root / "cache"
        cache.mkdir()
        (cache / "comic.cbz").write_bytes(b"cbz")
        tg = Telegram("1:dummy", cache)
        tg.call = Mock(return_value={"file_path": "/var/lib/telegram-bot-api/comic.cbz", "file_size": 3})
        tg.download({"file_id": "3"}, self.root / "result")
        self.assertEqual((self.root / "result").read_bytes(), b"cbz")
        tg.call.return_value["file_path"] = "/var/lib/telegram-bot-api/../config.json"
        with self.assertRaises(TelegramError):
            tg.download({"file_id": "3"}, self.root / "result")

    def test_plan(self):
        zipped = filename("Архив.FB2.ZIP")
        self.assertEqual(plan(zipped, "ko", "keep"), "Архив.fb2.zip")
        self.assertEqual(plan(zipped, "stock", "auto"), "Архив.azw3")
        self.assertEqual(plan("a.fb2", "ko", "auto"), "a.fb2")
        self.assertEqual(plan("a.fb2", "stock", "auto"), "a.azw3")
        self.assertEqual(plan("a.fb2", "amazon", "auto"), "a.epub")
        self.assertEqual(plan("a.cbz", "ko", "auto"), "a.cbz")
        self.assertEqual(plan("a.pdf", "stock", "auto"), "a.pdf")
        with self.assertRaises(InvalidBook):
            plan("a.cbz", "amazon", "keep")
        with self.assertRaises(InvalidBook):
            plan("a.epub", "stock", "manga")

    def test_remote_shell(self):
        shell = shutil.which("sh")
        if not shell:
            self.skipTest("requires sh")
        name = "Том '$(touch bad)'.epub"
        folder = self.root / "папка с пробелами"
        def transmit(content, payload):
            script = remote_script(folder.name, name, hashlib.sha256(content).hexdigest())
            return subprocess.run([shell, "-c", script], input=payload, cwd=self.root).returncode
        self.assertEqual(transmit(b"full", b"ful"), 43)
        self.assertFalse((folder / name).exists())
        self.assertEqual(transmit(b"full", b"full"), 0)
        self.assertEqual(transmit(b"full", b"full"), 0)
        self.assertEqual(transmit(b"new", b"new"), 42)
        self.assertEqual((folder / name).read_bytes(), b"full")
        self.assertEqual(len(list(folder.iterdir())), 1)
