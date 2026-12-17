import re
import unicodedata
from pathlib import Path

MAX_FILE = 20 * 1024 * 1024
COMICS = {"cbz", "cbr", "cb7"}
AMAZON = {"epub", "pdf", "docx", "txt", "rtf", "html", "htm", "doc"}
STOCK = {"azw", "azw3", "mobi", "pdf", "txt"}
KOREADER = {"epub", "pdf", "txt", "djvu", "fb2", "mobi", "cbz", "rtf", "doc", "html", "htm"}
FORMATS = AMAZON | STOCK | KOREADER | COMICS | {"odt", "fbz", "lit", "prc", "pdb", "htmlz", "txtz"}
MODES = {"auto": "Авто", "keep": "Без конвертации", "azw3": "AZW3", "epub": "EPUB",
         "manga": "Манга ↤"}


class InvalidBook(ValueError):
    pass


def filename(name):
    name = unicodedata.normalize("NFC", name or "")
    zipped = name.lower().endswith(".fb2.zip")
    if zipped:
        name = name[:-8] + ".fbz"
    stem, _, ext = name.rpartition(".")
    ext = ext.lower()
    if not stem or ext not in FORMATS:
        raise InvalidBook("Прикрепите книгу как файл. Форматы — " + ", ".join(sorted(FORMATS)))
    stem = "".join(c if c.isprintable() else "_" for c in stem)
    stem = re.sub(r'[\\/:*?"<>|]', "_", stem).strip(" .").lstrip("-")
    stem = stem.encode()[:150].decode(errors="ignore").rstrip(" .") or "Book"
    if re.fullmatch(r"(?i)(con|prn|aux|nul|com\d|lpt\d)(\..*)?", stem):
        stem = "_" + stem
    return stem + (".fb2.zip" if zipped else "." + ext)


def check_size(size):
    if size is not None and size > MAX_FILE:
        raise InvalidBook("Больше 20 МБ. Положите файл в inbox на NanoPi и выберите /inbox.")
    if size is not None and size <= 0:
        raise InvalidBook("Файл пуст.")


def plan(name, reader, mode):
    zipped = name.endswith(".fb2.zip")
    ext = "fbz" if zipped else name.rsplit(".", 1)[1]
    compatible = {"stock": STOCK, "ko": KOREADER, "amazon": AMAZON}[reader]
    if mode == "keep":
        if reader == "amazon" and ext not in AMAZON:
            raise InvalidBook("Amazon не принимает этот формат. Выберите «Авто» или EPUB.")
        return name
    if mode == "auto" and ext in compatible:
        return name
    if mode == "manga" and ext not in COMICS:
        raise InvalidBook("Для режима манги нужен CBZ, CBR или CB7. Для PDF используйте «Авто».")
    target = ("azw3" if reader == "stock" else "epub") if mode in ("auto", "manga") else mode
    if target not in ("azw3", "epub") or (reader == "amazon" and target != "epub"):
        raise InvalidBook("Выберите формат заново.")
    if ext == "doc":
        raise InvalidBook("Для конвертации старого DOC сохраните его в DOCX.")
    return str(Path(name[:-4] if zipped else name).with_suffix("." + target))
