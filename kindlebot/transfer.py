import hashlib
import json
import logging
import os
import shlex
import smtplib
import ssl
import subprocess
import tempfile
import time
import uuid
from email.message import EmailMessage
from email.utils import formatdate, make_msgid
from pathlib import Path

from .books import COMICS
from .config import MIB
from .store import STATUS, Store
from .telegram import TelegramError

log = logging.getLogger(__name__)


class Failure(Exception):
    pass


class Offline(Failure):
    pass


def convert(cfg, job, directory, diagnostics=False):
    source = directory / "source"
    if job["source"] == job["output"]:
        return source
    result = directory / "converted"
    if result.is_file():
        return result
    original = job["source"]
    if original.endswith(".fb2.zip"):
        original = original[:-8] + ".fbz"
    ext = original.rsplit(".", 1)[1]
    out = job["output"].rsplit(".", 1)[1]
    limit = cfg["max_local_mb"] * MIB
    container = "kindle-" + uuid.uuid4().hex
    with tempfile.TemporaryDirectory(dir=directory) as work:
        work = Path(work)
        # Bind only the book and a fresh scratch directory into the sandbox.
        source.chmod(0o644)
        work.chmod(0o777)
        command = [
            "docker", "run", "--rm", "--name", container, "--network=none",
            "--user=65534:65534", "--cap-drop=ALL", "--security-opt=no-new-privileges",
            "--read-only", "--tmpfs=/tmp:rw,nosuid,nodev,size=64m,mode=1777",
            "--pids-limit=128", "--memory=" + cfg["converter_memory"],
            "--cpus=1", "--ulimit", f"fsize={limit}:{limit}",
            "--mount", f"type=bind,src={source},dst=/input.{ext},readonly",
            "--mount", f"type=bind,src={work},dst=/work",
            "--workdir=/work", "-e", "HOME=/work", "-e", "TMPDIR=/work",
            cfg["converter_image"], f"/input.{ext}", f"/work/book.{out}",
            "--output-profile", "tablet", "--title=" + Path(original).stem,
        ]
        if ext in COMICS:
            command += ["--comic-image-size", "1264x1680", "--output-format", "jpg"]
            if job["mode"] == "manga":
                command += ["--right2left"]
        try:
            output_stream = None if diagnostics else subprocess.DEVNULL
            proc = subprocess.run(command, timeout=1200, stdout=output_stream, stderr=output_stream)
        except subprocess.TimeoutExpired:
            subprocess.run(["docker", "rm", "-f", container], timeout=30,
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            raise Failure("Calibre не завершил работу за 20 минут.") from None
        except FileNotFoundError:
            raise Failure("Docker не установлен.") from None
        output = work / f"book.{out}"
        if proc.returncode or output.is_symlink() or not output.is_file() or not 0 < output.stat().st_size <= limit:
            raise Failure(f"Ошибка Calibre/Docker ({proc.returncode}). Проверьте формат, образ и память.")
        output.chmod(0o600)
        os.replace(output, result)
    return result


def remote_script(folder, name, digest):
    # A stable name and content check also cover a lost SSH acknowledgement.
    return f"""set -eu
dir={shlex.quote(folder)}
name={shlex.quote(name)}
hash={digest}
case "$dir" in /mnt/us/*) [ -d /mnt/us/documents ] || exit 44 ;; esac
mkdir -p "$dir"
cd "$dir"
command -v sha256sum >/dev/null || exit 41
if [ -e "$name" ]; then
    actual=$(sha256sum < "$name")
    [ "${{actual%% *}}" = "$hash" ] && exit 0
    exit 42
fi
tmp=".kdb-$hash.part"
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
actual=$(sha256sum < "$tmp")
[ "${{actual%% *}}" = "$hash" ] || exit 43
mv "$tmp" "$name"
"""


def push(dev, dest, name, file):
    args = [
        "ssh", "-F", "/dev/null", "-T", "-oBatchMode=yes", "-oIdentitiesOnly=yes",
        "-oStrictHostKeyChecking=yes", "-oConnectTimeout=8", "-oServerAliveInterval=15",
        "-oServerAliveCountMax=2", "-oGlobalKnownHostsFile=/dev/null",
        "-oUserKnownHostsFile=" + dev["known_hosts"], "-p", str(dev["port"]),
        "-i", dev["key"], dev["user"] + "@" + dev["host"],
    ]
    with file.open("rb") as stream:
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
        stream.seek(0)
        script = remote_script(dest["path"], name, digest)
        try:
            proc = subprocess.run(args + [script], stdin=stream, stdout=subprocess.DEVNULL,
                                  stderr=subprocess.PIPE, timeout=900)
        except subprocess.TimeoutExpired:
            raise Offline("Таймаут SSH. Проверьте Wi-Fi ридера.") from None
        except FileNotFoundError:
            raise Failure("Нужен openssh-client на NanoPi.") from None
    if proc.returncode == 255:
        if any(s in proc.stderr.lower() for s in (b"host key", b"permission denied", b"bad permissions",
                                                  b"identification has changed", b"bad configuration")):
            raise Failure("SSH отклонил ключ. Проверьте known_hosts и права ключа.")
        raise Offline("Kindle недоступен. Проверьте Wi-Fi и SSH.")
    if proc.returncode:
        raise Failure({41: "На ридере нет sha256sum.", 42: "Одноимённый файл отличается. Переименуйте книгу.",
                       43: "Контрольная сумма не совпала.", 44: "Недоступен раздел /mnt/us."}.get(proc.returncode,
                       "Ошибка записи на Kindle. Проверьте папку и свободное место."))


def mail(cfg, address, name, file):
    if file.stat().st_size > cfg["max_attachment_mb"] * MIB:
        raise Failure("Вложение превышает лимит почты. Отправьте напрямую по Wi-Fi.")
    msg = EmailMessage()
    msg["From"], msg["To"] = cfg["sender"], address
    msg["Subject"] = "Kindle Delivery"
    msg["Date"], msg["Message-ID"] = formatdate(localtime=True), make_msgid()
    msg.set_content("Personal document")
    mime = {"epub": "application/epub+zip", "pdf": "application/pdf", "txt": "text/plain",
            "rtf": "application/rtf", "htm": "text/html", "html": "text/html",
            "doc": "application/msword",
            "docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}
    major, minor = mime[name.rsplit(".", 1)[1]].split("/")
    msg.add_attachment(file.read_bytes(), maintype=major, subtype=minor, filename=name)
    context = ssl.create_default_context()
    try:
        if cfg["security"] == "ssl":
            server = smtplib.SMTP_SSL(cfg["host"], cfg["port"], timeout=90, context=context)
        else:
            server = smtplib.SMTP(cfg["host"], cfg["port"], timeout=90)
        with server:
            if cfg["security"] == "starttls":
                server.starttls(context=context)
            server.login(cfg["user"], cfg["password"])
            server.send_message(msg)
    except smtplib.SMTPAuthenticationError:
        raise Failure("SMTP отклонил пароль. Проверьте учётные данные.") from None
    except (OSError, smtplib.SMTPException):
        raise Failure("Доставка SMTP не подтверждена. Проверьте почту перед повтором.") from None


def process(store, api, job):
    cfg = store.cfg
    ident = job["id"]
    dest = json.loads(job["dest"])
    error, delay = "", 0
    try:
        file = convert(cfg, job, store.files / str(ident))
        if "email" in dest:
            if not cfg.get("smtp"):
                raise Failure("SMTP отключён.")
            mail(cfg["smtp"], dest["email"], job["output"], file)
            state = "sent"
        else:
            dev = cfg.get("devices", {}).get(dest["device"])
            if not dev or not any(f["path"] == dest["path"] for f in dev["folders"].values()):
                raise Failure("Профиль или папка удалены из настроек.")
            push(dev, dest, job["output"], file)
            state = "done"
    except Offline as exc:
        error = str(exc)
        state = "pending"
        delay = min(900, 30 * 2 ** min(job["attempts"] - 1, 5))
    except Failure as exc:
        state, error = "failed", str(exc)
    except Exception as exc:
        log.error("Job %s: %s", ident, type(exc).__name__)
        state, error = "failed", "Проверьте накопитель и настройки службы."
    store.finish(ident, state, error, delay)
    if delay and job["attempts"] > 1:
        return
    if delay:
        error += " Повторю автоматически."
    if state == "sent":
        error = "Дальнейшую обработку выполняет Amazon."
    try:
        api.send(job["uid"], f"#{ident} · {STATUS[state]}\n{job['output']}\n{dest['label']}\n{error}".strip())
    except TelegramError:
        log.warning("Notification failed for job %s", ident)


def worker(cfg, api):
    store = Store(cfg)
    while True:
        job = store.claim()
        if job is None:
            time.sleep(2)
        else:
            process(store, api, job)
