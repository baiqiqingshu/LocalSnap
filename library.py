import os
import sqlite3
import time
from contextlib import closing
from datetime import datetime
from pathlib import Path

from PySide6.QtCore import QBuffer, QIODevice
from PySide6.QtGui import QGuiApplication


_IMAGE_EXTENSIONS = {
    ".jpg", ".jpeg", ".jpe", ".jfif", ".png", ".apng", ".bmp", ".gif",
    ".webp", ".ico", ".svg", ".svgz", ".tif", ".tiff",
    ".pbm", ".pgm", ".ppm", ".xbm", ".xpm", ".tga",
}


def scan(root: str) -> tuple[list[str], list[str]]:
    directories, images = [], []
    pending = [os.path.abspath(root)]
    while pending:
        folder = pending.pop()
        try:
            with os.scandir(folder) as entries:
                for entry in entries:
                    try:
                        if entry.is_symlink() or entry.is_junction():
                            continue
                        if entry.is_dir(follow_symlinks=False):
                            directories.append(entry.path)
                            pending.append(entry.path)
                        elif (os.path.splitext(entry.name)[1].lower() in _IMAGE_EXTENSIONS
                              and entry.is_file(follow_symlinks=False)):
                            images.append((entry.stat(follow_symlinks=False).st_mtime_ns, entry.path))
                    except OSError:
                        continue  # 文件可能在扫描过程中被移动。
        except OSError:
            if folder == os.path.abspath(root):
                raise
            continue
    directories.sort(key=str.casefold)
    images.sort(reverse=True)
    return directories, [path for _, path in images]


class Store:
    def __init__(self):
        base = os.environ.get("LOCALAPPDATA") or Path.home() / "AppData" / "Local"
        folder = Path(base) / "LocalSnap"
        folder.mkdir(parents=True, exist_ok=True)
        self._path = folder / "library.sqlite3"
        with closing(sqlite3.connect(self._path)) as db:
            db.executescript("""
                CREATE TABLE IF NOT EXISTS settings (
                    key TEXT PRIMARY KEY, value TEXT NOT NULL
                );
                CREATE TABLE IF NOT EXISTS images (
                    path TEXT PRIMARY KEY,
                    favorite INTEGER NOT NULL DEFAULT 0,
                    tags TEXT NOT NULL DEFAULT ''
                );
            """)

    def get(self, key: str, default: str = '') -> str:
        with closing(sqlite3.connect(self._path)) as db:
            row = db.execute("SELECT value FROM settings WHERE key=?", (key,)).fetchone()
            return row[0] if row else default

    def put(self, key: str, value: str) -> None:
        with closing(sqlite3.connect(self._path)) as db, db:
            db.execute("INSERT OR REPLACE INTO settings(key,value) VALUES (?,?)", (key, value))

    def metadata(self) -> tuple[set[str], dict[str, str]]:
        favorites, labels = set(), {}
        with closing(sqlite3.connect(self._path)) as db:
            for path, favorite, tags in db.execute("SELECT path,favorite,tags FROM images"):
                if favorite:
                    favorites.add(path)
                if tags:
                    labels[path] = tags
        return favorites, labels

    def set_favorite(self, paths: list[str], enabled: bool) -> None:
        with closing(sqlite3.connect(self._path)) as db, db:
            db.executemany("""
                INSERT INTO images(path,favorite) VALUES (?,?)
                ON CONFLICT(path) DO UPDATE SET favorite=excluded.favorite
            """, ((os.path.abspath(p), int(enabled)) for p in paths))

    def set_tags(self, paths: list[str], tags: str) -> None:
        with closing(sqlite3.connect(self._path)) as db, db:
            db.executemany("""
                INSERT INTO images(path,tags) VALUES (?,?)
                ON CONFLICT(path) DO UPDATE SET tags=excluded.tags
            """, ((os.path.abspath(p), tags) for p in paths))


def _clipboard():
    app = QGuiApplication.instance()
    if not isinstance(app, QGuiApplication) or not app.thread().isCurrentThread():
        raise RuntimeError("请在应用程序主线程中操作剪贴板。")
    return app.clipboard()


def _attempts():
    for delay in (0, 0.02, 0.04, 0.08, 0.16, 0.2):
        if delay:
            time.sleep(delay)
        yield


def copy_text(text: str) -> None:
    clipboard = _clipboard()
    for _ in _attempts():
        try:
            # Qt 写入失败时可能只记录警告，因此要读回确认。
            clipboard.setText(text)
            if clipboard.text().replace("\r\n", "\n") == text.replace("\r\n", "\n"):
                if text or clipboard.ownsClipboard():
                    return
        except RuntimeError:
            continue
    raise RuntimeError("无法复制文字，剪贴板可能被其他程序占用，请稍后重试。")


def paste_image(folder: str) -> str:
    clipboard = _clipboard()
    for _ in _attempts():
        try:
            image = clipboard.image()
            if not image.isNull():
                break
        except RuntimeError:
            continue
    else:
        raise RuntimeError("剪贴板中没有可读取的图片，或剪贴板被占用，请稍后重试。")

    buffer = QBuffer()
    if not buffer.open(QIODevice.OpenModeFlag.WriteOnly) or not image.save(buffer, "PNG"):
        raise RuntimeError("无法将剪贴板图片编码为 PNG。")
    data = bytes(buffer.data())
    buffer.close()

    target = Path(folder).absolute()
    stem = datetime.now().strftime("LocalSnap_%Y%m%d_%H%M%S")
    for index in range(10000):
        suffix = f"_{index}" if index else ""
        path = target / f"{stem}{suffix}.png"
        try:
            output = path.open("xb")
        except FileExistsError:
            continue
        except OSError as exc:
            raise RuntimeError(f"无法创建图片，请检查目录及写入权限：{path}") from exc
        try:
            with output:
                output.write(data)
        except OSError as exc:
            try:
                path.unlink(missing_ok=True)
            except OSError:
                pass
            raise RuntimeError(f"图片写入失败，请检查磁盘空间：{path}") from exc
        return str(path)
    raise RuntimeError("同名图片过多，请稍后重试。")
