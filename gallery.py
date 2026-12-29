"""虚拟化本地图片画廊。"""

import os
from bisect import bisect_right
from collections import OrderedDict
from threading import Event

from PySide6.QtCore import (
    QObject, QPoint, QRect, QRunnable, QSize, Qt, QThreadPool, QTimer, Signal, Slot,
)
from PySide6.QtGui import (
    QColor, QCursor, QImage, QImageReader, QKeySequence, QPainter, QPen, QPixmap,
)
from PySide6.QtWidgets import (
    QApplication, QAbstractScrollArea, QDialog, QHBoxLayout, QLabel, QPushButton,
    QSizePolicy, QVBoxLayout,
)


class _Results(QObject):
    image = Signal(int, int, QImage)
    ratios = Signal(int, object)


class _Read(QRunnable):
    def __init__(self, results, generation, index, path, limit):
        super().__init__()
        self.args = results, generation, index, path, limit

    def run(self):
        results, generation, index, path, limit = self.args
        reader = QImageReader(path)
        reader.setAutoTransform(True)
        size = reader.size()
        box = QSize(limit, limit)
        if max(size.width(), size.height()) > limit:
            reader.setScaledSize(size.scaled(box, Qt.KeepAspectRatio))
        image = reader.read()
        if max(image.width(), image.height()) > limit:
            image = image.scaled(box, Qt.KeepAspectRatio, Qt.SmoothTransformation)
        results.image.emit(generation, index, image)


class _Measure(QRunnable):
    """只读取尺寸，不把整组图片解码到内存。"""

    def __init__(self, results, generation, paths, stop):
        super().__init__()
        self.args = results, generation, paths, stop

    def run(self):
        results, generation, paths, stop = self.args
        ratios = []
        for path in paths:
            if stop.is_set():
                return
            reader = QImageReader(path)
            size = reader.size()
            if reader.transformation().value & 4:  # EXIF 方向包含 90 度旋转
                size.transpose()
            ratios.append(1.0 if size.isEmpty() else size.height() / size.width())
        results.ratios.emit(generation, ratios)


class _Preview(QDialog):
    def __init__(self, gallery, index):
        super().__init__(gallery)
        self.setAttribute(Qt.WA_DeleteOnClose)
        self.setStyleSheet(
            "QDialog{background:#171b21} QLabel{color:white}"
            "QPushButton{background:#303841;color:white;border-radius:6px;padding:9px 18px}"
            "QPushButton:hover{background:#087f72}"
        )
        self.paths = gallery._paths
        self.index = index
        self.pixmap = QPixmap()
        self.results = _Results()
        self.results.image.connect(self._loaded, Qt.QueuedConnection)
        self.busy = False
        self.picture = QLabel()
        self.picture.setAlignment(Qt.AlignCenter)
        self.picture.setMinimumSize(1, 1)
        self.picture.setSizePolicy(QSizePolicy.Ignored, QSizePolicy.Ignored)
        self.title = QLabel()
        self.title.setTextFormat(Qt.PlainText)
        self.title.setAlignment(Qt.AlignCenter)
        self.title.setMinimumWidth(1)
        layout = QVBoxLayout(self)
        layout.addWidget(self.picture, 1)
        bar = QHBoxLayout()
        layout.addLayout(bar)
        for text, step in (("← 上一张", -1), ("下一张 →", 1), ("关闭", 0)):
            button = QPushButton(text)
            button.setFocusPolicy(Qt.NoFocus)
            button.clicked.connect(lambda checked=False, s=step: self._step(s))
            bar.addWidget(button)
            if step == -1:
                bar.addWidget(self.title, 1)
        self.resize(self.screen().availableGeometry().size() * 0.88)
        self._load()

    def _step(self, delta):
        if not delta:
            self.close()
            return
        self.index = (self.index + delta) % len(self.paths)
        self._load()

    def keyPressEvent(self, event):
        if event.key() in (Qt.Key_Left, Qt.Key_Right):
            self._step(-1 if event.key() == Qt.Key_Left else 1)
        else:
            super().keyPressEvent(event)

    def _load(self):
        path = self.paths[self.index]
        title = f"{self.index + 1} / {len(self.paths)}    {os.path.basename(path)}"
        self.setWindowTitle(title)
        self.title.setText(title)
        self.pixmap = QPixmap()
        self.picture.setText("正在加载…")
        if not self.busy:
            self.busy = True
            limit = min(4096, int(max(self.width(), self.height()) * self.devicePixelRatioF()))
            QThreadPool.globalInstance().start(_Read(self.results, 0, self.index, path, limit))

    @Slot(int, int, QImage)
    def _loaded(self, generation, index, image):
        self.busy = False
        if self.index != index:
            self._load()
        elif image.isNull():
            self.picture.setText("无法打开此图片")
        else:
            self.pixmap = QPixmap.fromImage(image)
            self._fit()

    def resizeEvent(self, event):
        super().resizeEvent(event)
        self._fit()

    def _fit(self):
        if not self.pixmap.isNull():
            self.picture.setPixmap(self.pixmap.scaled(
                self.picture.size(), Qt.KeepAspectRatio, Qt.SmoothTransformation
            ))


class Gallery(QAbstractScrollArea):
    selectionChanged = Signal()
    GAP = 14
    CAPTION = 32
    CACHE_BYTES = 64 * 1024 * 1024

    def __init__(self, parent=None):
        super().__init__(parent)
        self.setFrameShape(QAbstractScrollArea.NoFrame)
        self.setHorizontalScrollBarPolicy(Qt.ScrollBarAlwaysOff)
        self.setFocusPolicy(Qt.StrongFocus)
        self.setAccessibleName("图片画廊")
        self._paths = []
        self._favorites = set()
        self._selected = set()
        self._anchor = None
        self._start = self._band = None
        self._scroll = QTimer(self, interval=35)
        self._scroll.timeout.connect(self._auto_scroll)
        self._waterfall = False
        self._rects = []
        self._columns = []
        self._ratios = None
        self._stop = None
        self._generation = 0
        self._results = _Results()
        self._results.image.connect(self._loaded, Qt.QueuedConnection)
        self._results.ratios.connect(self._measured, Qt.QueuedConnection)
        self._pending = set()
        self._cache = OrderedDict()
        self._bytes = 0

    def set_items(self, paths: list[str], favorites: set[str], *, refresh=False):
        self._favorites = set(favorites)
        if not refresh and self._paths == paths:
            self.viewport().update()
            return
        selected = self.selected_paths()
        self._end_drag()
        self._generation += 1
        if self._stop:
            self._stop.set()
            self.destroyed.disconnect(self._stop.set)
        self._stop = self._ratios = None
        self._paths = list(paths)
        self._cache.clear()
        self._bytes = 0
        self.verticalScrollBar().setValue(0)
        self._layout()
        self._measure()
        keep = set(selected)
        self._selected = {i for i, path in enumerate(paths) if path in keep}
        self._anchor = min(self._selected, default=None)
        if selected != self.selected_paths():
            self.selectionChanged.emit()

    def set_waterfall(self, enabled: bool):
        if enabled != self._waterfall:
            self._waterfall = enabled
            self._measure()
            self._layout()

    def _measure(self):
        if self._waterfall and self._paths and self._stop is None:
            self._stop = Event()
            self.destroyed.connect(self._stop.set)
            QThreadPool.globalInstance().start(
                _Measure(self._results, self._generation, self._paths, self._stop)
            )

    @Slot(int, object)
    def _measured(self, generation, ratios):
        if generation == self._generation:
            self._ratios = ratios
            if self._waterfall:
                self._layout()

    def resizeEvent(self, event):
        super().resizeEvent(event)
        self._layout()

    def _layout(self):
        width = self.viewport().width()
        gap = self.GAP
        count = max(1, (width - gap) // (186 + gap))
        tile = max(1, (width - gap) // count - gap)
        tops = [gap] * count
        self._columns = [[] for _ in tops]
        self._rects = []
        for i in range(len(self._paths)):
            col = i % count
            h = round(tile * 0.79)
            if self._waterfall and self._ratios:
                col = tops.index(min(tops))
                h = max(54, min(tile * 4, round(tile * self._ratios[i])))
            rect = QRect(gap + col * (tile + gap), tops[col], tile, h + self.CAPTION)
            self._rects.append(rect)
            self._columns[col].append((rect.bottom(), i))
            tops[col] += rect.height() + gap
        bar = self.verticalScrollBar()
        bar.setSingleStep(48)
        bar.setPageStep(self.viewport().height())
        bar.setRange(0, max(0, max(tops) - bar.pageStep()))
        self.viewport().update()

    def _inside(self, area):
        for column in self._columns:
            first = bisect_right(column, (area.top(),))
            for j in range(first, len(column)):
                i = column[j][1]
                rect = self._rects[i]
                if rect.top() > area.bottom():
                    break
                if area.intersects(rect):
                    yield i

    @Slot(int, int, QImage)
    def _loaded(self, generation, i, image):
        self._pending.discard((generation, i))
        if generation == self._generation:
            pix = QPixmap.fromImage(image)
            cost = max(1024, pix.width() * pix.height() * max(4, pix.depth() // 8))
            self._cache[i] = pix, cost
            self._bytes += cost
            while self._bytes > self.CACHE_BYTES:
                self._bytes -= self._cache.popitem(last=False)[1][1]
        self.viewport().update()

    def paintEvent(self, event):
        p = QPainter(self.viewport())
        p.fillRect(self.viewport().rect(), QColor("#f5f6f8"))
        p.setRenderHints(QPainter.Antialiasing | QPainter.SmoothPixmapTransform)
        if not self._paths:
            p.setPen(QColor("#687384"))
            p.drawText(self.viewport().rect(), Qt.AlignCenter, "暂无图片")
        offset = self.verticalScrollBar().value()
        p.translate(0, -offset)
        area = self.viewport().rect().translated(0, offset)
        for i in self._inside(area):
            self._draw_tile(p, i)
        if self._band is not None:
            p.setPen(QColor("#087f72"))
            p.setBrush(QColor(8, 127, 114, 35))
            p.drawRect(self._band)
        p.end()

    def _draw_tile(self, p, i):
        path = self._paths[i]
        rect = self._rects[i]
        selected = i in self._selected
        teal = QColor("#087f72")
        p.setBrush(QColor("#e0f4ef" if selected else "#ffffff"))
        p.setPen(QPen(teal, 2) if selected else QPen(QColor("#e1e5ea")))
        p.drawRoundedRect(rect.adjusted(1, 1, -1, -1), 9, 9)
        box = rect.adjusted(5, 5, -5, -self.CAPTION)
        if i in self._cache:
            self._cache.move_to_end(i)
            pix, _ = self._cache[i]
            if pix.isNull():
                p.setPen(QColor("#79838d"))
                p.drawText(box, Qt.AlignCenter, "无法读取")
            elif box.isValid():
                dest = QRect(QPoint(), pix.size().scaled(box.size(), Qt.KeepAspectRatio))
                dest.moveCenter(box.center())
                p.drawPixmap(dest, pix)
        else:
            p.fillRect(box, QColor("#edf0f3"))
            key = self._generation, i
            if len(self._pending) < 4 and key not in self._pending:
                self._pending.add(key)
                QThreadPool.globalInstance().start(_Read(self._results, *key, path, 320))
        label = rect.adjusted(9, rect.height() - self.CAPTION, -9, -1)
        if path in self._favorites:
            p.setPen(QColor("#d88b08"))
            p.drawText(label, Qt.AlignLeft | Qt.AlignVCenter, "★")
            label.adjust(21, 0, 0, 0)
        p.setPen(teal if selected else QColor("#263340"))
        name = p.fontMetrics().elidedText(os.path.basename(path), Qt.ElideMiddle, label.width())
        p.drawText(label, Qt.AlignVCenter | Qt.AlignLeft, name)

    def selected_paths(self) -> list[str]:
        return [self._paths[i] for i in sorted(self._selected)]

    def select_paths(self, paths: list[str]):
        self._end_drag()
        wanted = set(paths)
        indices = {i for i, path in enumerate(self._paths) if path in wanted}
        self._anchor = min(indices, default=None)
        self._select(indices)

    def _select(self, indices):
        if indices != self._selected:
            self._selected = indices
            self.viewport().update()
            self.selectionChanged.emit()

    def keyPressEvent(self, event):
        if event.matches(QKeySequence.SelectAll):
            self._end_drag()
            self._select(set(range(len(self._paths))))
        else:
            super().keyPressEvent(event)

    def _content_pos(self, point):
        return point + QPoint(0, self.verticalScrollBar().value())

    def _hit(self, point):
        return next(self._inside(QRect(point, QSize(1, 1))), None)

    def mousePressEvent(self, event):
        if event.button() != Qt.LeftButton:
            return super().mousePressEvent(event)
        self.setFocus()
        self._start = self._content_pos(event.position().toPoint())
        i = self._hit(self._start)
        self._ctrl = bool(event.modifiers() & Qt.ControlModifier)
        shift = bool(event.modifiers() & Qt.ShiftModifier)
        self._base = self._selected if self._ctrl or shift else set()
        if i is None:
            if not shift and not self._ctrl:
                self._anchor = None
            self._select(self._base)
        elif shift and self._anchor is not None:
            lo, hi = sorted((self._anchor, i))
            span = set(range(lo, hi + 1))
            self._select(self._base | span if self._ctrl else span)
        else:
            self._anchor = i
            self._select(self._base ^ {i} if self._ctrl else {i})

    def mouseMoveEvent(self, event):
        if self._start is None or not event.buttons() & Qt.LeftButton:
            return
        pos = event.position().toPoint()
        distance = (self._content_pos(pos) - self._start).manhattanLength()
        if self._band is None and distance < QApplication.startDragDistance():
            return
        self._drag(pos)
        if pos.y() < 0 or pos.y() >= self.viewport().height():
            self._scroll.start()
        else:
            self._scroll.stop()

    def _auto_scroll(self):
        pos = self.viewport().mapFromGlobal(QCursor.pos())
        bar = self.verticalScrollBar()
        if 0 <= pos.y() < self.viewport().height() or self._start is None:
            self._scroll.stop()
            return
        bar.setValue(bar.value() + (-24 if pos.y() < 0 else 24))
        self._drag(pos)

    def _drag(self, pos):
        self._band = QRect(self._start, self._content_pos(pos)).normalized()
        hits = set(self._inside(self._band))
        self._select(self._base ^ hits if self._ctrl else self._base | hits)
        self.viewport().update()

    def _end_drag(self):
        self._scroll.stop()
        self._start = self._band = None
        self._base = set()
        self.viewport().update()

    def mouseReleaseEvent(self, event):
        if event.button() == Qt.LeftButton:
            self._end_drag()
        else:
            super().mouseReleaseEvent(event)

    def mouseDoubleClickEvent(self, event):
        if event.button() == Qt.LeftButton:
            i = self._hit(self._content_pos(event.position().toPoint()))
            self._end_drag()
            if i is not None:
                _Preview(self, i).open()
        else:
            super().mouseDoubleClickEvent(event)
