# LocalSnap

直接浏览 Windows 文件夹中的图片，把选中的截图路径和分析要求一起交给本地 AI 工具。可以和 Pixcall 使用同一个目录，不需要迁移素材。

[下载 Windows x64 单文件版](https://github.com/baiqiqingshu/LocalSnap/releases/latest/download/LocalSnap.exe) · 需要 Microsoft Edge WebView2 运行时。升级时直接运行新版，原来的收藏、标签和分析要求保留。

## 从截图到分析

1. 运行 `LocalSnap.exe`，选择素材根目录。也可以把文件夹拖到 EXE 图标上启动。
2. 在左侧选分类。按 `Ctrl + V` 把剪贴板中的截图保存为新的 PNG；浏览父分类时，新文件写入该分类本身。
3. 按住 `Ctrl` 逐张选择，按住 `Shift` 连选，或从空白处拖出选框。双击预览，左右方向键切图，滚轮缩放，`Esc` 退出。
4. 用 `Ctrl + Shift + C` 复制每行一个的绝对路径，或编辑分析要求，点击「复制给 AI」。
5. 把文本粘贴到能读取这些文件的本地 AI 工具中。仅支持文本输入的远程聊天页面无法通过路径看到图片。

自 0.2.1 起，两种复制方式均直接写入 Windows Unicode 文本，路径间使用 CRLF 换行。如果提示「文字已写入，但剪贴板回读校验失败」，可先粘贴确认，不必反复复制。只有确认剪贴板正由其他窗口打开时才会显示对应 PID。详见 [剪贴板修复说明](docs/v0.2.1.md)。

例如，选中几张交易截图后，可以把要求改成：

> 请逐张标出入场前已经可见的做空信号，再总结共同特征。区分观察和推测，不要用入场后的走势反推信号。

## 窗口与文件管理

- 拖动顶部空白处移动窗口。点右上角关闭按钮将窗口隐藏到系统托盘；单击托盘图标恢复，右键可退出程序。
- 双击左侧目录名称展开或折叠子目录。扫描时跳过 `.git` 等以点号开头的子目录。
- 从资源管理器拖入图片，将其复制到当前选中目录。重名自动编号，不覆盖已有文件。
- 右键单张图片或多选区，可复制路径、生成 AI 文本、收藏、编辑标签或删除。预览时点击图片外的空白处返回列表。
- **删除会影响磁盘上的原文件**，不是仅从图库移除。勾选后按 `Delete` 或点击删除，核对确认框再移到 Windows 回收站。共用同一目录的其他应用也会看到文件变化。

## 文件与隐私

LocalSnap 不上传图片，不调用 AI 接口。收藏和标签按完整路径保存在当前 Windows 用户的本地数据库中，不写入原图。外部移动或重命名文件后，旧路径上的标记不会自动跟随。粘贴的新图片是普通文件，同目录的其他软件也能看到。

配置和标记保存在 `%LOCALAPPDATA%\LocalSnap\library.sqlite3`。缩略图保存在同级 `thumbs` 目录，原图移动或删除后缓存可能暂时保留。关闭程序后可单独清理 `thumbs`，下次浏览时自动重建。外部文件变化可按 `F5` 刷新。

## 本地构建

Windows x64，Go 1.26.4、Wails CLI v2.16.0。前端使用原生 ES 模块，无需 Node 或 Python。首次构建可在项目目录执行：

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.16.0
.\build.ps1
```

输出为 `dist\LocalSnap.exe`。设计和实现边界见 [0.2 迁移说明](docs/v0.2.md)。

## 第三方组件

复制反馈改编自 DawnUI Copy Done，采用 [PolyForm Noncommercial 1.0.0](https://polyformproject.org/licenses/noncommercial/1.0.0/)，商业使用需另获作者许可。完整条款保留在 `frontend/index.html`。

Required Notice: Copyright 2026 清晨方白晓 (Fang Baixiao in the morning)
