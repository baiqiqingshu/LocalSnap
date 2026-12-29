const normalize = path => path.replaceAll('\\', '/').replace(/\/+$/, '')
const imagesType = 'application/x-localsnap-images'
const folderType = 'application/x-localsnap-folder'
const icons = {
  folder: 'M2 18V6a2 2 0 0 1 2-2h5l3 3h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2Z',
  arrow: 'M9 6l6 6-6 6',
  trash: 'M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7m4-7v7',
}
function icon(name) {
  const el = document.createElement('i')
  el.dataset.icon = name
  el.innerHTML = `<svg viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="${icons[name]}"/></svg>`
  return el
}

let resetDrag

export function renderTree({root, dirs = [], folder, expanded, onSelect, onCreate, onDelete, onMenu, onMoveFolder, onMoveImages, onReorder}) {
  resetDrag?.()
  const tree = document.getElementById('tree')
  const nodes = new Map()
  for (const path of [root, ...dirs]) {
    const key = normalize(path)
    if (!nodes.has(key)) nodes.set(key, {key, path, children: []})
  }
  const top = nodes.get(normalize(root))
  let selected = nodes.get(normalize(folder || root)) || top
  for (const [key, node] of nodes) {
    if (node === top) continue
    node.parentKey = key.slice(0, key.lastIndexOf('/'))
    const parent = nodes.get(node.parentKey) || top
    parent.children.push(node)
  }

  let source, active, timer, scrollTimer, speed
  function clearTarget() {
    clearTimeout(timer)
    if (active) delete active.dataset.drop
    active = null
  }
  function leave() {
    clearTarget()
    clearInterval(scrollTimer)
    speed = 0
  }
  resetDrag = () => {
    leave()
    source?.row.classList.remove('tree-dragging')
    source = null
  }
  tree.ondragend = resetDrag
  tree.ondragleave = event => {
    if (!tree.contains(event.relatedTarget)) leave()
  }

  function handleDrag(event) {
    const data = event.dataTransfer
    if (!data || data.types.includes('Files')) return
    const images = data.types.includes(imagesType)
    if (!images && !(source && data.types.includes(folderType))) return

    const row = event.target.closest('.branch')
    const target = row && nodes.get(row.dataset.key)
    const valid = target && (images || (source !== target && !target.key.startsWith(source.key + '/')))
    let mode = 'move'
    if (valid && !images && target !== top && source.parentKey === target.parentKey) {
      const rect = row.getBoundingClientRect()
      const ratio = (event.clientY - rect.top) / rect.height
      if (ratio < .25) mode = 'before'
      else if (ratio > .75) mode = 'after'
    }
    event.preventDefault()
    data.dropEffect = valid ? 'move' : 'none'
    if (event.type === 'drop') {
      const from = source
      resetDrag()
      if (!valid) return
      if (images) {
        let ids
        try { ids = JSON.parse(data.getData(imagesType)) } catch { return }
        if (Array.isArray(ids) && ids.length) onMoveImages(ids, target.path)
      } else if (mode === 'move') onMoveFolder(from.path, target.path)
      else onReorder(from.path, target.path, mode === 'after')
      return
    }

    const bounds = tree.getBoundingClientRect()
    const next = event.clientY < bounds.top + 24 ? -6 : event.clientY > bounds.bottom - 24 ? 6 : 0
    if (speed !== next) {
      clearInterval(scrollTimer)
      speed = next
      if (speed) scrollTimer = setInterval(() => { tree.scrollTop += speed }, 20)
    }
    if (!valid) return clearTarget()
    if (active === row && row.dataset.drop === mode) return
    clearTarget()
    active = row
    row.dataset.drop = mode
    if (mode === 'move' && target.sync && !expanded.has(target.path)) {
      timer = setTimeout(() => {
        expanded.add(target.path)
        target.sync()
      }, 550)
    }
  }
  tree.ondragover = tree.ondrop = handleDrag

  function render(node, container) {
    const {key, path, children} = node
    const row = node.row = document.createElement('div')
    row.className = 'branch'
    row.dataset.key = key
    row.oncontextmenu = event => onMenu(event, path)
    const toggle = document.createElement('button')
    const button = node.button = document.createElement('button')
    button.setAttribute('aria-pressed', String(node === selected))
    button.title = path
    const label = document.createElement('span')
    label.textContent = key.split('/').pop() || path
    button.append(icon('folder'), label)
    button.onclick = () => {
      selected = node
      onSelect(path)
    }
    if (node !== top) {
      button.draggable = true
      button.ondragstart = event => {
        source = node
        event.dataTransfer.effectAllowed = 'move'
        event.dataTransfer.setData(folderType, path)
        row.classList.add('tree-dragging')
      }
    }
    const create = document.createElement('button')
    create.className = 'tree-create'
    create.title = '新建子目录'
    create.setAttribute('aria-label', `在 ${path} 下新建子目录`)
    create.textContent = '+'
    create.onclick = () => onCreate(path)
    row.append(toggle, button, create)
    if (node !== top) {
      const remove = document.createElement('button')
      remove.className = 'tree-delete'
      remove.title = '删除目录 (Delete)'
      remove.setAttribute('aria-label', `删除目录 ${path}`)
      remove.append(icon('trash'))
      remove.onclick = () => onDelete(path)
      row.append(remove)
    }
    container.append(row)
    if (!children.length) {
      toggle.style.visibility = 'hidden'
      return
    }
    toggle.title = '展开或折叠子目录'
    toggle.append(icon('arrow'))
    const group = document.createElement('div')
    group.className = 'children'
    container.append(group)
    node.sync = () => {
      group.hidden = !expanded.has(path)
      toggle.setAttribute('aria-expanded', String(!group.hidden))
      if (!group.hidden && !group.hasChildNodes()) {
        // “全部图片”和“我的收藏”通过 filter() 选中根目录，不触发 onSelect。
        if (top.button.getAttribute('aria-pressed') === 'true') selected = top
        children.forEach(child => render(child, group))
      }
    }
    toggle.onclick = () => {
      if (!expanded.delete(path)) expanded.add(path)
      node.sync()
    }
    button.ondblclick = () => toggle.click()
    node.sync()
  }
  const fragment = document.createDocumentFragment()
  render(top, fragment)
  tree.replaceChildren(fragment)
  return nodes
}
