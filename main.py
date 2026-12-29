import os
import sys
from threading import Thread

from PySide6.QtCore import Qt, Signal, Slot
from PySide6.QtGui import QIcon, QKeySequence, QShortcut
from PySide6.QtWidgets import (
    QApplication, QButtonGroup, QDialog, QFileDialog, QFrame, QHBoxLayout,
    QInputDialog, QLabel, QLineEdit, QMainWindow, QMessageBox, QPlainTextEdit,
    QPushButton, QTextEdit, QTreeWidget, QTreeWidgetItem, QVBoxLayout, QWidget,
)

from gallery import Gallery
from library import Store, copy_text, paste_image, scan


DEFAULT_REQUEST = "请分析以下交易截图，归纳其中共同的做空特征，并结合具体截图说明入场信号和风险。"
STYLE = """
QMainWindow, QWidget#workspace { background: #f5f6f8; }
QFrame#sidebar, QFrame#toolbar, QFrame#actions {
    background: white; border: 1px solid #e3e7eb; border-radius: 10px;
}
QLabel, QPushButton, QLineEdit, QTreeWidget, QPlainTextEdit {
    font: 13px "Microsoft YaHei UI"; color: #24343b;
}
QLabel#brand { font-size: 21px; font-weight: 700; color: #087f72; }
QLabel#muted { font-size: 12px; color: #677782; }
QPushButton, QLineEdit, QPlainTextEdit {
    background: white; border: 1px solid #dce2e6; border-radius: 6px; padding: 6px 11px;
}
QPushButton:hover, QLineEdit:focus, QPlainTextEdit:focus { border-color: #087f72; }
QPushButton:checked { background: #e4f5f1; color: #087f72; border-color: #bce4db; }
QPushButton#primary { background: #087f72; border-color: #087f72; color: white; }
QPushButton#primary:hover { background: #066c61; }
QPushButton:disabled, QPushButton#primary:disabled {
    background: #f4f6f8; color: #9aa6af; border-color: #e9edf0;
}
QTreeWidget { border: none; outline: none; background: white; }
QTreeWidget::item { height: 30px; padding-left: 3px; border-radius: 5px; }
QTreeWidget::item:hover { background: #f5f6f8; }
QTreeWidget::item:selected { background: #e4f5f1; color: #087f72; }
"""


def panel(layout, name, vertical=False):
    frame = QFrame()
    frame.setObjectName(name)
    layout.addWidget(frame)
    box = QVBoxLayout(frame) if vertical else QHBoxLayout(frame)
    box.setContentsMargins(12, 12, 12, 12)
    box.setSpacing(8)
    return box


def button(layout, text, callback, primary=False):
    btn = QPushButton(text)
    if primary:
        btn.setObjectName("primary")
    btn.clicked.connect(callback)
    layout.addWidget(btn)
    return btn


class MainWindow(QMainWindow):
    scanned = Signal(int, object, str)

    def __init__(self, directory=""):
        super().__init__()
        self.store = Store()
        self.favorites, self.tags = self.store.metadata()
        self.root = self.folder = ""
        self.pending_image = ""
        self.nodes = {}
        self.paths = []
        self.generation = 0
        self.busy = False
        self.setWindowTitle("LocalSnap")
        self.resize(1180, 760)
        workspace = QWidget()
        workspace.setObjectName("workspace")
        self.setCentralWidget(workspace)
        self.setStyleSheet(STYLE)
        body = QHBoxLayout(workspace)
        body.setContentsMargins(12, 12, 12, 12)
        body.setSpacing(12)

        side = panel(body, "sidebar", vertical=True)
        side.parentWidget().setFixedWidth(224)
        brand = QLabel("LocalSnap")
        brand.setObjectName("brand")
        side.addWidget(brand)
        button(side, "打开根目录", self.choose_root, primary=True)
        self.only_favorites = button(side, "仅显示收藏", self.filter_items)
        self.only_favorites.setCheckable(True)
        caption = QLabel("目录 · 包含子目录")
        caption.setObjectName("muted")
        side.addWidget(caption)
        self.tree = QTreeWidget()
        self.tree.setHeaderHidden(True)
        self.tree.setIndentation(15)
        self.tree.setUniformRowHeights(True)
        self.tree.currentItemChanged.connect(self.change_folder)
        side.addWidget(self.tree, 1)
        paste = button(side, "粘贴图片    Ctrl+V", self.paste)
        paste.setToolTip("将剪贴板图片保存到当前选中的目录")

        right = QVBoxLayout()
        right.setSpacing(10)
        body.addLayout(right, 1)
        top = panel(right, "toolbar")
        self.search = QLineEdit()
        self.search.setPlaceholderText("搜索文件名、目录或标签")
        self.search.setClearButtonEnabled(True)
        self.search.textChanged.connect(self.filter_items)
        top.addWidget(self.search, 1)
        self.modes = QButtonGroup(self)
        for index, title in enumerate(("网格", "瀑布流")):
            mode = button(top, title, self.change_mode)
            mode.setCheckable(True)
            self.modes.addButton(mode, index)
        waterfall = self.store.get("waterfall") == "1"
        self.modes.button(int(waterfall)).setChecked(True)
        button(top, "刷新", self.refresh).setToolTip("刷新目录和图片 (F5)")
        self.gallery = Gallery()
        self.gallery.set_waterfall(waterfall)
        right.addWidget(self.gallery, 1)

        bottom = panel(right, "actions")
        self.count = QLabel()
        bottom.addWidget(self.count)
        bottom.addStretch()
        self.favorite = button(bottom, "收藏", self.toggle_favorite)
        tags = button(bottom, "编辑标签", self.edit_tags)
        paths = button(bottom, "复制路径", self.copy_paths)
        paths.setToolTip("Ctrl+Shift+C")
        button(bottom, "AI 要求", self.edit_request)
        ai = button(bottom, "复制给 AI", self.copy_ai, primary=True)
        self.actions = [self.favorite, tags, paths, ai]
        self.gallery.selectionChanged.connect(self.update_actions)
        QShortcut(QKeySequence("Ctrl+Shift+C"), self, activated=self.copy_paths)
        QShortcut(QKeySequence("F5"), self, activated=self.refresh)
        self.paste_key = QShortcut(QKeySequence("Ctrl+V"), self, activated=self.paste)
        QApplication.instance().focusChanged.connect(self.focus_changed)
        self.visible_count = 0
        self.update_actions()
        root = directory or self.store.get("root")
        if root:
            self.open_root(root)
        else:
            self.statusBar().showMessage("打开根目录以浏览本地图片")

    def focus_changed(self, old, new):
        self.paste_key.setEnabled(not isinstance(new, (QLineEdit, QTextEdit, QPlainTextEdit)))

    def error(self, message):
        QMessageBox.warning(self, "LocalSnap", str(message))

    def choose_root(self):
        root = QFileDialog.getExistingDirectory(self, "打开根目录", self.root)
        if root:
            self.open_root(root)

    def open_root(self, root):
        root = os.path.abspath(root)
        if not os.path.isdir(root):
            self.error(f"无法打开目录：{root}")
            return
        self.root = self.folder = root
        self.store.put("root", root)
        self.setWindowTitle(f"LocalSnap  —  {root}")
        self.nodes.clear()
        self.pending_image = ""
        self.tree.clear()
        self.paths = []
        self.only_favorites.setChecked(False)
        self.search.clear()
        self.filter_items()
        self.refresh()

    def refresh(self):
        if not self.root:
            self.choose_root()
            return
        self.generation += 1
        generation, root = self.generation, self.root
        self.busy = True
        self.statusBar().showMessage(f"正在扫描：{root}")

        def worker():
            try:
                result, error = scan(root), ""
            except Exception as exc:
                result, error = None, str(exc)
            try:
                self.scanned.emit(generation, result, error)
            except RuntimeError:
                pass  # Window already closed.

        Thread(target=worker, daemon=True).start()

    @Slot(int, object, str)
    def finish_scan(self, generation, result, error):
        if generation != self.generation:
            return
        self.busy = False
        self.statusBar().clearMessage()
        if result is None:
            self.error(f"扫描失败：{error}")
            return
        directories, self.paths = result
        self.favorites, self.tags = self.store.metadata()
        expanded = {path for path, node in self.nodes.items() if node.isExpanded()}
        self.tree.blockSignals(True)
        self.tree.clear()
        self.nodes = {}
        for path in [self.root, *directories]:
            parent = self.nodes.get(os.path.dirname(path), self.tree)
            node = QTreeWidgetItem(parent, [os.path.basename(path) or path])
            node.setData(0, Qt.ItemDataRole.UserRole, path)
            node.setToolTip(0, path)
            node.setExpanded(path == self.root or path in expanded)
            self.nodes[path] = node
        if self.folder not in self.nodes:
            self.folder = self.root
        self.tree.setCurrentItem(self.nodes[self.folder])
        self.tree.blockSignals(False)
        self.filter_items(refresh=True)
        if self.pending_image and self.pending_image in self.paths:
            self.gallery.select_paths([self.pending_image])
        self.pending_image = ""

    def change_folder(self, node):
        if node:
            self.folder = node.data(0, Qt.ItemDataRole.UserRole)
            self.filter_items()

    def change_mode(self):
        enabled = self.modes.checkedId() == 1
        self.gallery.set_waterfall(enabled)
        self.store.put("waterfall", str(int(enabled)))

    def filter_items(self, *, refresh=False):
        query = self.search.text().strip().casefold()
        prefix = os.path.join(self.folder, "")
        favorites = self.only_favorites.isChecked()
        items = [p for p in self.paths if p.startswith(prefix)
                 and (not favorites or p in self.favorites)
                 and (not query or query in p.casefold() or query in self.tags.get(p, "").casefold())]
        self.visible_count = len(items)
        self.gallery.set_items(items, self.favorites, refresh=refresh)
        self.update_actions()
        if not self.busy:
            self.statusBar().showMessage(self.folder)

    def update_actions(self):
        selected = self.gallery.selected_paths()
        self.count.setText(f"{self.visible_count} 张图片    已选 {len(selected)}")
        for action in self.actions:
            action.setEnabled(bool(selected))
        unfavorite = selected and self.favorites.issuperset(selected)
        self.favorite.setText("取消收藏" if unfavorite else "收藏")

    def toggle_favorite(self):
        paths = self.gallery.selected_paths()
        self.store.set_favorite(paths, not self.favorites.issuperset(paths))
        self.favorites, self.tags = self.store.metadata()
        self.filter_items()

    def edit_tags(self):
        paths = self.gallery.selected_paths()
        values = {self.tags.get(p, "") for p in paths}
        text, ok = QInputDialog.getText(
            self, "编辑标签", f"替换所选 {len(paths)} 张图片的标签（留空清除）",
            text=values.pop() if len(values) == 1 else "")
        if ok:
            self.store.set_tags(paths, text.strip())
            self.favorites, self.tags = self.store.metadata()
            self.filter_items()

    def edit_request(self):
        dialog = QInputDialog(self)
        dialog.setWindowTitle("复制给 AI")
        dialog.setLabelText("分析要求（自动附加图片数量和路径）")
        dialog.setOption(QInputDialog.InputDialogOption.UsePlainTextEditForTextInput)
        dialog.setTextValue(self.store.get("ai_request", DEFAULT_REQUEST))
        dialog.setOkButtonText("保存")
        dialog.setCancelButtonText("取消")
        dialog.resize(480, 240)
        if dialog.exec() == QDialog.DialogCode.Accepted:
            self.store.put("ai_request", dialog.textValue().strip() or DEFAULT_REQUEST)

    def copy_paths(self):
        self.copy_selection(False)

    def copy_ai(self):
        self.copy_selection(True)

    def copy_selection(self, for_ai):
        paths = self.gallery.selected_paths()
        if not paths:
            self.statusBar().showMessage("请先选择图片", 2500)
            return
        text = "\n".join(paths)
        if for_ai:
            request = self.store.get("ai_request", DEFAULT_REQUEST)
            text = f"{request}\n\n图片数量：{len(paths)} 张\n图片路径：\n{text}"
        try:
            copy_text(text)
            self.statusBar().showMessage(f"已复制 {len(paths)} 张图片的路径" + ("及分析要求" if for_ai else ""), 3000)
        except Exception as exc:
            self.error(f"复制失败：{exc}")

    def paste(self):
        if not self.folder:
            self.choose_root()
            if not self.folder:
                return
        try:
            self.pending_image = paste_image(self.folder)
        except Exception as exc:
            self.error(f"粘贴失败：{exc}")
            return
        self.only_favorites.setChecked(False)
        self.search.clear()
        self.refresh()


if __name__ == "__main__":
    app = QApplication(sys.argv)
    app.setApplicationName("LocalSnap")
    app.setWindowIcon(QIcon(os.path.join(os.path.dirname(__file__), "localsnap.ico")))
    window = MainWindow(sys.argv[1] if len(sys.argv) > 1 else "")
    window.show()
    sys.exit(app.exec())
