# LocalSnap 0.1 实施方案

用 Python 3.12、PySide6 Essentials 做 Windows 原生桌面窗口，PyInstaller 发布单文件。无需导入、转换或上传图片；仅粘贴时在当前目录新建 PNG。

- `main.py`：目录树和递归浏览、搜索、收藏与标签、可编辑分析要求、复制路径和提示词、粘贴及错误反馈。
- `gallery.py`：网格与瀑布流、后台缩略图、Ctrl/Shift/框选和大图预览。
- `library.py`：后台扫描、SQLite 按绝对路径记录元数据和设置，数据放在 LocalAppData；剪贴板重试与防覆盖写入。
- 首次选择素材目录，后续恢复。切换目录或刷新时丢弃旧扫描结果。AI 功能只生成文本，由用户交给能读取本地文件的工具。
- 发布流程：构建 `dist/LocalSnap.exe`，提交源码、推送私有 GitHub 仓库并附加 EXE 到版本发布。原型不编写测试代码。
