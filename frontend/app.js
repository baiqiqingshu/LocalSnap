import {Gallery} from './gallery.js'
import {renderTree} from './tree.js'

const actionStyle = document.createElement('link')
actionStyle.rel = 'stylesheet'
actionStyle.href = new URL('./actions.css', import.meta.url).href
document.head.append(actionStyle)

const $ = id => document.getElementById(id)
const icons = {
  open: 'M3 18V6a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2M3 18l3-7h16l-3 9H3z',
  photo: 'M5 3h14q2 0 2 2v14q0 2-2 2H5q-2 0-2-2V5q0-2 2-2Zm-2 14 5-5 4 4 5-6 4 5M9 8a1 1 0 1 1-2 0 1 1 0 1 1 2 0',
  heart: 'M12 21S2 15 2 9a5.4 5.4 0 0 1 10-3 5.4 5.4 0 0 1 10 3c0 6-10 12-10 12Z',
  paste: 'M8 5H5a1 1 0 0 0-1 1v14q0 1 1 1h14q1 0 1-1V6a1 1 0 0 0-1-1h-3M8 3h8v4H8zM8 12h8m-8 4h5',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0ZM16 16l5 5',
  refresh: 'M20 4v6h-6M4 20v-6h6M20 10a8.3 8.3 0 0 0-15-3M4 14a8.3 8.3 0 0 0 15 3',
  grid: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
  waterfall: 'M3 3h7v10H3zM14 3h7v4h-7zM3 17h7v4H3zM14 11h7v10h-7z',
  tag: 'M3 3h9l10 10-9 9L3 12ZM9 8a1 1 0 1 1-2 0 1 1 0 1 1 2 0',
  copy: 'M10 8h9q2 0 2 2v9q0 2-2 2h-9q-2 0-2-2v-9q0-2 2-2ZM16 8V5q0-2-2-2H5q-2 0-2 2v9q0 2 2 2h3',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  checkbox: 'M5 3h14q2 0 2 2v14q0 2-2 2H5q-2 0-2-2V5q0-2 2-2ZM7 12l3 3 7-7',
  sliders: 'M3 7h4m4 0h10M3 17h10m4 0h4M7 5h4v4H7zM13 15h4v4h-4z',
  spark: 'M10 4q1 8 8 9-7 1-8 9-1-8-8-9 7-1 8-9ZM19 2v6m-3-3h6',
}
function draw(el, name) {
  el.dataset.icon = name
  el.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${icons[name]}"/></svg>`
  return el
}
document.querySelectorAll('[data-icon]').forEach(el => draw(el, el.dataset.icon))

const api = window.go.main.App
const defaultRequest = '请分析以下交易截图，归纳其中共同的做空特征，并结合具体截图说明入场信号和风险。'
let root = '', folder = '', request = defaultRequest
let items = [], visible = [], selected = [], favorites = false, waterfall = false
let dirs = [], expanded = new Set(), nodes = new Map()
let busy = false, noticeTimer, copyTimer, searchTimer
const editor = $('editor')
editor.oncancel = event => {
  if (busy) event.preventDefault()
}
$('gallery').hidden = true
const gallery = new Gallery($('gallery'), selection => {
  selected = selection
  updateActions()
}, openMenu, (ids, target, after) => reorder('images', ids, target, after))

function notify(text, error = false) {
  clearTimeout(noticeTimer)
  $('notice').hidden = !text
  $('notice').textContent = text
  $('notice').classList.toggle('error', error)
  if (error) noticeTimer = setTimeout(() => notify(''), 5500)
}

// Serialize bridge operations, including the refresh belonging to a paste.
async function run(label, operation) {
  if (busy) return
  closeMenu()
  busy = true
  const previous = document.activeElement
  notify('')
  $('sidebar').inert = $('workspace').inert = editor.inert = true
  try {
    await operation()
  } catch (err) {
    const detail = err?.message || String(err)
    const message = label === '复制' ? detail : `${label}失败：${detail}`
    if (editor.open) editor.querySelector('output').textContent = message
    else notify(message, true)
  } finally {
    busy = false
    $('sidebar').inert = $('workspace').inert = editor.inert = false
    if (document.activeElement === document.body && previous !== document.body) {
      previous.focus({preventScroll: true})
      if (document.activeElement === document.body && !editor.open) {
        const fallback = $('gallery').hidden ? $('start') : $('gallery').querySelector('[role="listbox"]')
        fallback?.focus({preventScroll: true})
      }
    }
  }
}

const nameOf = path => path.split(/[\\/]/).pop() || path
const normalize = path => path.replaceAll('\\', '/').replace(/\/$/, '')
const pressed = (el, value) => el.setAttribute('aria-pressed', String(value))
const paths = () => selected.map(item => item.path)
const allMarked = () => selected.length > 0 && selected.every(item => item.favorite)

function updateActions() {
  $('count').textContent = `已选 ${selected.length} 张`
  for (const id of ['favorite', 'tags', 'paths', 'ai', 'delete']) $(id).disabled = !selected.length
  $('favorite').querySelector('span').textContent = allMarked() ? '取消收藏' : '收藏'
  $('favorite').classList.toggle('marked', allMarked())
}

function buildTree() {
  if (folder !== root && !dirs.includes(folder)) folder = root
  nodes = renderTree({
    root, dirs, folder, expanded,
    onSelect(path) {
      folder = path
      filter()
    },
    onCreate,
    onDelete: askDeleteFolder,
    onMenu: openFolderMenu,
    onMoveFolder: (source, target) => move('移动目录', () => api.MoveFolder(source, target)),
    onMoveImages: (ids, target) => move('移动图片', () => api.MoveImages(ids, target), target),
    onReorder: (source, target, after) => reorder('dirs', [source], target, after),
  })
}

function onCreate(parent) {
  if (!parent) return notify('请先打开目录', true)
  editName({parent})
}

function rename(source) {
  if (source) {
    if (source !== root) editName({source})
  } else if (selected.length === 1) editName({image: selected[0]})
}

function editName({parent, source, image}) {
  if (busy || document.querySelector('dialog[open]')) return
  closeMenu()
  const title = parent ? '新建文件夹' : image ? '重命名图片' : '重命名目录'
  const original = parent ? '' : nameOf(image ? image.path : source)
  const dot = image ? original.lastIndexOf('.') : -1
  const suffix = dot < 0 ? '' : original.slice(dot)
  const focusTarget = path => {
    const target = image ? gallery.scroll : nodes.get(normalize(path))?.button
    target?.focus({preventScroll: true})
  }
  // Give the native dialog a visible focus target to restore on cancel.
  if (!parent) focusTarget(source)
  const field = $('tag-input')
  $('prompt').hidden = true
  field.hidden = false
  field.value = dot < 0 ? original : original.slice(0, dot)
  $('edit-title').textContent = title
  $('hint').textContent = parent ? `创建位置：${parent}` : image
    ? `仅修改文件主名，保留原后缀 ${suffix}。` : `原目录：${source}`
  const output = editor.querySelector('output')
  output.textContent = ''
  editor.querySelector('form').onsubmit = async event => {
    event.preventDefault()
    if (busy) return
    const name = field.value.trim()
    if (!name) {
      output.textContent = image ? '请输入图片主名' : '请输入文件夹名称'
      return field.focus()
    }
    output.textContent = ''
    await run(title, async () => {
      const path = parent ? await api.CreateFolder(parent, name)
        : image ? await api.RenameImage(image.id, name) : await api.RenameFolder(source, name)
      editor.close()
      try {
        if (image) await scan(root, [path])
        else await scan(root, [], path, source)
      } catch (err) {
        notify(`${title}成功；刷新失败，请按 F5 刷新：${err?.message || err}`, true)
      }
    })
    if (editor.open) field.focus()
    else if (!parent) focusTarget(folder)
  }
  editor.showModal()
  field.focus()
  field.select()
}

function move(label, operation, imageTarget) {
  return run(label, async () => {
    let result
    try {
      result = await operation()
    } catch (error) {
      // A batch may have moved some files before failing.
      try { await scan(root) } catch (refreshError) {
        throw new Error(`${error.message || error}；刷新失败：${refreshError.message || refreshError}`)
      }
      throw error
    }
    if (imageTarget) await scan(root, result, imageTarget)
    else await scan(root, [], result)
  })
}

function reorder(kind, ids, target, after) {
  const images = kind === 'images'
  const all = images ? items : dirs
  const key = entry => images ? String(entry.id) : entry
  const parent = path => path.slice(0, Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\')))
  const scope = images ? visible : dirs.filter(path => parent(path) === parent(target))
  const wanted = new Set(ids.map(String))
  target = String(target)
  if (!wanted.size || wanted.has(target)) return
  const moving = [], rest = []
  for (const entry of scope) {
    if (wanted.has(key(entry))) moving.push(entry)
    else rest.push(entry)
  }
  const index = rest.findIndex(entry => key(entry) === target)
  if (index < 0 || moving.length !== wanted.size) return
  const at = index + (after ? 1 : 0)
  const sorted = rest.slice(0, at).concat(moving, rest.slice(at))
  // Replace only visible slots; filtered images and unrelated branches stay put.
  const slots = new Set(scope)
  let i = 0
  const next = all.map(entry => slots.has(entry) ? sorted[i++] : entry)
  return run('保存排序', async () => {
    await api.SaveOrder(kind, images ? next.map(item => item.path) : next)
    if (images) {
      items = next
      filter()
    } else {
      dirs = next
      buildTree()
    }
  })
}

function filter() {
  clearTimeout(searchTimer)
  searchTimer = null
  const query = $('search').value.trim().toLowerCase()
  const prefix = folder === root ? '' : normalize(folder) + '/'
  visible = !favorites && !prefix && !query ? items : items.filter(item =>
    (!favorites || item.favorite) &&
    (!prefix || item.normalizedPath.startsWith(prefix)) &&
    (!query || item.searchPath.includes(query) || item.searchTags.includes(query)))
  pressed($('all'), !favorites)
  pressed($('favorites'), favorites)
  for (const node of nodes.values()) if (node.button) pressed(node.button, node.path === folder)
  $('heading').textContent = folder === root ? (favorites ? '我的收藏' : '全部图片') : nameOf(folder)
  $('heading').title = folder
  $('paste').title = folder ? `粘贴到 ${folder}` : '选择目录并粘贴图片'
  $('total').textContent = `${visible.length} 张`
  $('gallery').hidden = !visible.length
  $('empty').hidden = visible.length !== 0
  if (!visible.length) {
    const filtered = query || favorites
    const [title, detail, action] = !root
      ? ['打开你的本地图库', '选择一个目录，即可浏览其中及子目录里的图片', '打开目录']
      : filtered
        ? [query ? '没有找到匹配的图片' : '这里还没有收藏', '试试其他目录，或清除当前筛选', '清除筛选']
        : ['这个目录还没有图片', '按 Ctrl + V 粘贴图片，或选择其他目录', '切换目录']
    $('empty').querySelector('h2').textContent = title
    $('empty').querySelector('p').textContent = detail
    $('start').querySelector('span').textContent = action
    $('start').onclick = root && filtered ? () => show(false) : choose
  }
  gallery.setItems(visible)
  updateActions()
}

function show(marked) {
  folder = root
  $('search').value = ''
  favorites = marked
  filter()
}

async function scan(target, imported = [], reveal = '', renamedFrom = '') {
  notify('正在扫描目录…')
  const data = await api.Scan(target)
  if (data.root !== root || imported.length || reveal) {
    favorites = false
    $('search').value = ''
  }
  if (data.root !== root) {
    gallery.clear()
    root = folder = data.root
    expanded = new Set([root])
    document.title = `LocalSnap — ${root}`
  }
  items = data.items || []
  for (const item of items) {
    item.normalizedPath = normalize(item.path)
    item.searchPath = item.path.toLowerCase()
    item.searchTags = item.tags.toLowerCase()
  }
  dirs = (data.dirs || []).filter(path => path !== root)
  if (reveal) {
    folder = reveal
    const key = normalize(reveal)
    if (renamedFrom) {
      const oldKey = normalize(renamedFrom)
      expanded = new Set([...expanded].map(path => {
        const previous = normalize(path)
        return previous === oldKey || previous.startsWith(oldKey + '/')
          ? reveal + path.slice(renamedFrom.length) : path
      }))
    }
    expanded.add(root)
    for (const path of dirs) {
      if (key.startsWith(normalize(path) + '/') || (!renamedFrom && path === reveal)) expanded.add(path)
    }
  }
  buildTree()
  if (reveal) nodes.get(normalize(folder))?.button?.scrollIntoView({block: 'nearest'})
  $('all').querySelector('small').textContent = items.length
  updateFavorites()
  filter()
  if (imported.length) gallery.select(imported)
  notify('')
}
function updateFavorites() {
  $('favorites').querySelector('small').textContent = items.filter(item => item.favorite).length
}
function choose() {
  return run('打开目录', async () => {
    const path = await api.Choose()
    if (!path) return
    if (path === root) return show(false)
    await scan(path)
  })
}
function refresh() {
  return root ? run('刷新', () => scan(root)) : choose()
}
function importImages(action, load) {
  return run(`${action}图片或刷新目录`, async () => {
    const target = folder || await api.Choose()
    if (!target) return
    if (!root) await scan(target)
    notify(`正在${action}图片…`)
    const result = await load(folder)
    const imported = result.paths || [], errors = result.errors || []
    await scan(root || target, imported)
    const summary = `已${action} ${imported.length} 张图片`
    if (errors.length) notify(`${summary}，${errors.length} 项失败：${errors[0]}`, true)
    else {
      notify(summary)
      noticeTimer = setTimeout(() => notify(''), 2500)
    }
  })
}
function paste() {
  return importImages('粘贴', target => api.Paste(target))
}

const dropHint = document.createElement('div')
dropHint.id = 'drop-hint'
dropHint.hidden = true
document.body.append(dropHint)
function hideDrop() {
  dropHint.hidden = true
}
window.addEventListener('dragover', event => {
  if (!event.dataTransfer?.types.includes('Files')) return
  event.preventDefault()
  if (busy || document.querySelector('dialog[open]')) return hideDrop()
  if (dropHint.hidden) {
    dropHint.textContent = folder ? `松开以导入图片到\n${folder}` : '松开后选择图片导入目录'
    dropHint.hidden = false
  }
}, true)
window.addEventListener('dragleave', event => {
  if (!event.relatedTarget) hideDrop()
}, true)
for (const type of ['drop', 'dragend', 'blur']) window.addEventListener(type, hideDrop, true)
window.runtime.OnFileDrop((_x, _y, files) => {
  hideDrop()
  if (!files?.length || busy || document.querySelector('dialog[open]')) return
  importImages('导入', target => api.Import(target, files))
}, false)

function setMode(value) {
  waterfall = value
  pressed($('grid'), !value)
  pressed($('waterfall'), value)
  gallery.setWaterfall(value)
}
function changeMode(value) {
  if (waterfall === value) return
  run('保存视图', async () => {
    await api.Setting('waterfall', value ? '1' : '0')
    setMode(value)
  })
}

function applyMetadata(targets, field, value) {
  const changed = new Set(targets)
  for (const item of items) {
    if (!changed.has(item.path)) continue
    item[field] = value
    if (field === 'tags') item.searchTags = value.toLowerCase()
  }
  if (field === 'favorite') updateFavorites()
  filter()
}
$('favorite').onclick = () => run('更新收藏', async () => {
  const targets = paths(), value = !allMarked()
  await api.Favorite(targets, value)
  applyMetadata(targets, 'favorite', value)
})

function edit(ai) {
  const targets = paths()
  const field = ai ? $('prompt') : $('tag-input')
  $('prompt').hidden = !ai
  $('tag-input').hidden = ai
  $('edit-title').textContent = ai ? 'AI 分析要求' : '编辑标签'
  $('hint').textContent = ai ? '复制给 AI 时会自动附加图片数量和路径。留空恢复默认。'
    : `替换所选 ${targets.length} 张图片的标签，留空清除。`
  field.value = ai ? request : new Set(selected.map(item => item.tags)).size === 1 ? selected[0].tags : ''
  editor.querySelector('output').textContent = ''
  editor.querySelector('form').onsubmit = event => {
    event.preventDefault()
    const value = field.value.trim()
    run('保存', async () => {
      if (ai) {
        await api.Setting('ai_request', value || defaultRequest)
        request = value || defaultRequest
      } else {
        await api.Tags(targets, value)
        applyMetadata(targets, 'tags', value)
      }
      editor.close()
    })
  }
  editor.showModal()
  field.select()
}

function copy(ai) {
  if (!selected.length) return notify('请先选择图片', true)
  run('复制', async () => {
    clearTimeout(copyTimer)
    document.querySelector('.cpy.done')?.classList.remove('done')
    const prefix = ai ? `${request}\n\n图片数量：${selected.length} 张\n图片路径：\n` : ''
    await api.Copy(prefix + paths().join('\n'))
    const button = $(ai ? 'ai' : 'paths')
    if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
      button.animate([{transform: 'scale(1)'}, {transform: 'scale(.93)'}, {transform: 'scale(1)'}], {duration: 260})
    }
    button.parentElement.classList.add('done')
    copyTimer = setTimeout(() => button.parentElement.classList.remove('done'), 1600)
  })
}

const confirmation = document.createElement('dialog')
confirmation.id = 'recycle-dialog'
confirmation.className = 'recycle-dialog'
confirmation.setAttribute('aria-labelledby', 'recycle-title')
confirmation.innerHTML = `
  <h2 id="recycle-title"></h2>
  <p>此操作会将以下原文件移至系统回收站，不仅仅是从图库中移除。</p>
  <pre></pre>
  <div><button autofocus>取消</button><button class="recycle">移至回收站</button></div>`
document.body.append(confirmation)
const [cancelDelete, confirmDelete] = confirmation.querySelectorAll('button')
cancelDelete.onclick = () => confirmation.close()
function askDelete() {
  if (busy || !selected.length || document.querySelector('dialog[open]')) return
  const ids = selected.map(item => item.id)
  $('recycle-title').textContent = `删除 ${ids.length} 张图片？`
  const list = confirmation.querySelector('pre')
  list.textContent = paths().join('\n')
  confirmDelete.onclick = () => {
    confirmation.close()
    run('移入回收站', async () => {
      let result = `已移入回收站 ${ids.length} 张`
      let failed = false
      try {
        await api.Recycle(ids)
      } catch (err) {
        failed = true
        result = `移入回收站失败：${err?.message || String(err)}`
      }
      try {
        await scan(root)
      } catch (err) {
        return notify(`${result}；目录刷新失败，请按 F5 刷新：${err?.message || String(err)}`, true)
      }
      notify(result, failed)
      if (!failed) noticeTimer = setTimeout(() => notify(''), 2500)
    })
  }
  confirmation.showModal()
  list.scrollTop = 0
  cancelDelete.focus()
}
$('delete').onclick = askDelete

const folderDialog = document.createElement('dialog')
folderDialog.id = 'folder-recycle-dialog'
folderDialog.className = 'recycle-dialog'
folderDialog.setAttribute('aria-labelledby', 'folder-recycle-title')
folderDialog.innerHTML = `
  <h2 id="folder-recycle-title">删除整个目录？</h2>
  <p>以下整个目录及其所有子目录和文件（包括隐藏文件和非图片文件）均会移入系统回收站。</p>
  <pre></pre>
  <div><button autofocus>取消</button><button class="recycle">移至回收站</button></div>`
document.body.append(folderDialog)
const [cancelFolder, confirmFolder] = folderDialog.querySelectorAll('button')
cancelFolder.onclick = () => folderDialog.close()
function askDeleteFolder(path) {
  if (busy || !path || document.querySelector('dialog[open]')) return
  const key = normalize(path)
  const node = nodes.get(key)
  if (!node || key === normalize(root)) return
  closeMenu()
  const target = folderDialog.querySelector('pre')
  target.textContent = path
  confirmFolder.onclick = () => {
    folderDialog.close()
    run('目录移入回收站', async () => {
      await api.RecycleFolder(path)
      const current = normalize(folder)
      if (current === key || current.startsWith(key + '/')) {
        folder = nodes.get(node.parentKey)?.path || root
      }
      try {
        await scan(root)
      } catch (err) {
        return notify(`目录已移入回收站；刷新失败，请按 F5 刷新：${err?.message || String(err)}`, true)
      }
      notify('目录已移入回收站')
      noticeTimer = setTimeout(() => notify(''), 2500)
    })
  }
  folderDialog.showModal()
  target.scrollTop = 0
  cancelFolder.focus()
}

const menu = document.createElement('div')
menu.id = 'image-actions'
menu.tabIndex = -1
menu.hidden = true
document.body.append(menu)
let menuFolder = ''
function closeMenu() {
  menu.hidden = true
  menuFolder = ''
}
function openFolderMenu(event, path) {
  event.preventDefault()
  if (busy || document.querySelector('dialog[open]')) return
  const actions = [['create', '新建子目录', () => onCreate(path)]]
  if (path !== root) actions.push(
    ['rename', '重命名 (F2)', () => rename(path)],
    ['delete', '删除目录', () => askDeleteFolder(path)])
  showMenu(event, actions, path)
}
function openMenu(event) {
  event.preventDefault()
  if (busy || !selected.length || document.querySelector('dialog[open]')) return
  const batch = selected.length > 1 ? '批量' : ''
  showMenu(event, [
    ['paths', '复制路径'], ['ai', '复制给 AI'],
    ['favorite', batch + (allMarked() ? '取消收藏' : '收藏')],
    ['tags', '编辑标签'],
    ...(batch ? [] : [['rename', '重命名 (F2)', () => rename()]]),
    ['delete', `${batch}删除（${selected.length} 张）`]
  ])
}
function showMenu(event, actions, path = '') {
  menu.replaceChildren()
  menuFolder = path
  for (const [id, label, action] of actions) {
    const button = document.createElement('button')
    button.textContent = label
    if (id === 'delete') button.className = 'recycle'
    button.onclick = () => {
      closeMenu()
      if (action) action()
      else $(id).click()
    }
    menu.append(button)
  }
  menu.hidden = false
  menu.style.left = `${Math.max(6, Math.min(event.clientX, innerWidth - menu.offsetWidth - 6))}px`
  menu.style.top = `${Math.max(6, Math.min(event.clientY, innerHeight - menu.offsetHeight - 6))}px`
  menu.focus({preventScroll: true})
}
document.addEventListener('pointerdown', event => {
  if (!menu.contains(event.target)) closeMenu()
}, true)
menu.onfocusout = event => {
  if (!menu.contains(event.relatedTarget)) closeMenu()
}
window.addEventListener('blur', closeMenu)
window.addEventListener('resize', closeMenu)

$('choose').onclick = choose
$('new-folder').onclick = () => onCreate(folder)
$('refresh').onclick = refresh
$('paste').onclick = paste
$('all').onclick = () => show(false)
$('favorites').onclick = () => show(true)
$('search').oninput = $('search').oncompositionend = event => {
  clearTimeout(searchTimer)
  searchTimer = null
  if (event.isComposing) return
  if (!$('search').value) filter()
  else searchTimer = setTimeout(filter, 150)
}
$('search').onblur = () => {
  if (searchTimer) filter()
}
const checkboxes = $('checkboxes')
checkboxes.onclick = () => {
  const enabled = checkboxes.getAttribute('aria-pressed') !== 'true'
  pressed(checkboxes, enabled)
  gallery.setCheckboxes(enabled)
}

const sizeSlider = $('gallery-size')
const sizeKey = 'localsnap.gallerySize'
try {
  const saved = Number(localStorage.getItem(sizeKey))
  if (Number.isInteger(saved) && saved >= +sizeSlider.min && saved <= +sizeSlider.max) sizeSlider.value = saved
} catch {
  // Storage may be unavailable in the webview.
}
function applyGallerySize() {
  const px = sizeSlider.valueAsNumber
  $('gallery-pixels').value = `${px}px`
  gallery.setSize(px)
}
applyGallerySize()
sizeSlider.oninput = applyGallerySize
sizeSlider.onchange = () => {
  try {
    localStorage.setItem(sizeKey, sizeSlider.value)
  } catch {
    // Keep the in-memory preference for this session.
  }
}

$('grid').onclick = () => changeMode(false)
$('waterfall').onclick = () => changeMode(true)
$('tags').onclick = () => edit(false)
$('request').onclick = () => edit(true)
$('cancel').onclick = () => editor.close()
$('paths').onclick = () => copy(false)
$('ai').onclick = () => copy(true)
document.addEventListener('keydown', event => {
  if (event.defaultPrevented || event.isComposing || document.querySelector('dialog[open]')) return
  const key = event.key.toLowerCase()
  const input = event.target.closest('input:not([type=range]), textarea, [contenteditable]')
  let action
  if (key === 'f5') action = refresh
  else if (event.ctrlKey && event.shiftKey && !event.altKey && key === 'n') action = () => onCreate(folder)
  else if (key === 'escape' && !menu.hidden) action = closeMenu
  else if (!input && (key === 'delete' || key === 'f2')) {
    const row = event.target.closest('#tree .branch')
    const path = menuFolder || nodes.get(row?.dataset.key)?.path
    if (key === 'f2') {
      if (event.ctrlKey || event.altKey || event.shiftKey || event.metaKey) return
      action = () => rename(path)
    }
    else if (row || path) action = () => {
      closeMenu()
      askDeleteFolder(path)
    }
    else if (selected.length) action = () => {
      closeMenu()
      askDelete()
    }
  }
  else if (!input && event.ctrlKey && !event.altKey) {
    if (event.shiftKey && key === 'c') action = () => copy(false)
    if (!event.shiftKey && key === 'v') action = paste
  }
  if (!action) return
  event.preventDefault()
  if (!busy && !event.repeat) action()
})

run('初始化图库', async () => {
  try {
    const initial = await api.Init()
    request = initial.request || defaultRequest
    setMode(initial.waterfall)
    if (initial.root) await scan(initial.root)
  } finally {
    if (!root) filter()
  }
})
