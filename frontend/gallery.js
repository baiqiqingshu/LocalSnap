const GAP = 16, CAPTION = 34
const IMAGE_TYPE = 'application/x-localsnap-images'
const icons = {
  check: 'M5 12l5 5L20 7',
  heart: 'M12 21S2 15 2 8a5.5 5.5 0 0 1 10-3 5.5 5.5 0 0 1 10 3c0 7-10 13-10 13Z',
  close: 'M6 6l12 12M18 6 6 18',
  prev: 'M15 5l-7 7 7 7', next: 'M9 5l7 7-7 7',
  plus: 'M5 12h14M12 5v14', minus: 'M5 12h14',
  fit: 'M4 9V4h5m6 0h5v5m0 6v5h-5m-6 0H4v-5',
  search: 'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0ZM15 15l6 6'
}
function icon(name) {
  return `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${icons[name]}"/></svg>`
}
const filename = item => item.path.split(/[\\/]/).pop()
const clamp = (x, min, max) => Math.max(min, Math.min(max, x))

export class Gallery {
  constructor(container, onSelection, onContext, onReorder) {
    this.notify = onSelection
    this.items = []
    this.selected = new Set()
    this.anchor = this.cursor = -1
    this.nodes = new Map()
    this.ratios = new Map()
    this.size = 180
    const root = this.root = document.createElement('div')
    root.className = 'ls-gallery'
    root.innerHTML = `
      <div class="lg-scroll" tabindex="0" role="listbox" aria-label="图片" aria-multiselectable="true">
        <div class="lg-stage"></div><div class="lg-box" hidden></div>
      </div>
      <div class="lg-empty">${icon('search')}无结果</div>`
    container.replaceChildren(root)
    this.scroll = root.querySelector('.lg-scroll')
    this.stage = root.querySelector('.lg-stage')
    this.box = root.querySelector('.lg-box')
    this.empty = root.querySelector('.lg-empty')
    this.setupPreview()
    this.setupSelection(onContext)
    this.setupReorder(onReorder)
    this.scroll.addEventListener('scroll', () => this.schedule(), { passive: true })
    this.observer = new ResizeObserver(() => this.schedule())
    this.observer.observe(this.scroll)
    this.observer.observe(this.viewer)
    const watchDpr = () => {
      matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`)
        .addEventListener('change', watchDpr, {once: true})
      this.schedule()
    }
    watchDpr()
    this.schedule(true)
  }

  setItems(items) {
    // In-place tag and favorite edits leave the unfiltered list and layout intact.
    if (items === this.items) {
      for (const [i, node] of this.nodes) {
        node.querySelector('.lg-heart').hidden = !items[i].favorite
      }
      this.notifySelection()
      return
    }
    const paths = new Set(Array.from(this.selected, i => this.items[i].path))
    const anchor = this.items[this.anchor]?.path
    const cursor = this.items[this.cursor]?.path
    const preview = this.viewer.open && this.items[this.current]?.path
    this.stopDrag()
    this.endReorder()
    this.items = items
    this.anchor = this.cursor = -1
    const next = new Set()
    let current = -1
    items.forEach(({path}, i) => {
      if (paths.has(path)) next.add(i)
      if (path === anchor) this.anchor = i
      if (path === cursor) this.cursor = i
      if (path === preview) current = i
    })
    this.nodes.clear()
    this.scrollAnchor = null
    this.stage.replaceChildren()
    this.empty.hidden = !!items.length
    this.pending = null
    if (current !== -1) this.open(current)
    else this.viewer.close()
    this.schedule(true)
    this.commit(next, true)
  }

  setWaterfall(enabled) {
    this.waterfall = !!enabled
    this.schedule(true)
  }

  setSize(px) {
    const size = clamp(Math.round(px), 120, 480)
    if (!Number.isFinite(size) || size === this.size) return
    this.size = size
    clearTimeout(this.sizeTimer)
    this.sizeTimer = setTimeout(() => {
      this.sizeTimer = null
      this.schedule()
    }, 120)
    // Cards fill their lanes, so only a column-count change needs a reflow.
    if (this.columns(this.width) !== this.count) this.schedule(true)
  }

  columns(width) {
    return Math.max(1, Math.floor((width - GAP) / (this.size + GAP)))
  }

  select(paths) {
    const wanted = new Set(paths)
    const next = new Set()
    this.items.forEach((item, i) => { if (wanted.has(item.path)) next.add(i) })
    this.anchor = this.cursor = next.values().next().value ?? -1
    this.reveal(this.cursor)
    this.commit(next)
  }

  clear() {
    this.anchor = this.cursor = -1
    this.pending = null
    this.commit(new Set())
  }

  schedule(layout = false) {
    if (layout) this.dirty = true
    if (this.frame) return
    this.frame = requestAnimationFrame(() => {
      this.frame = null
      this.render()
    })
  }

  layout(width) {
    this.width = width
    this.dirty = false
    const count = this.count = this.columns(width)
    const w = this.w = Math.max(1, (width - GAP) / count - GAP)
    this.step = Math.round(w * .8) + CAPTION + GAP
    const n = this.items.length
    let height = Math.ceil(n / count) * this.step
    if (this.waterfall) {
      // Each lane is sorted vertically, so viewport and marquee queries can skip offscreen rows.
      this.lanes = Array.from({length: count}, () => [])
      const ends = new Float64Array(count)
      this.tops = new Float64Array(n)
      this.cols = new Uint32Array(n)
      for (let i = 0; i < n; i++) {
        let col = 0
        for (let j = 1; j < count; j++) if (ends[j] < ends[col]) col = j
        this.cols[i] = col
        this.tops[i] = ends[col] + GAP
        this.lanes[col].push(i)
        ends[col] += this.imageHeight(i) + CAPTION + GAP
      }
      height = Math.max(...ends)
    }
    this.stage.style.height = `${height + GAP}px`
  }

  imageHeight(i) {
    return Math.max(1, Math.round(this.w * (this.ratios.get(this.items[i].id) ?? .8)))
  }

  rect(i) {
    const col = this.waterfall ? this.cols[i] : i % this.count
    const top = this.waterfall ? this.tops[i] : GAP + Math.floor(i / this.count) * this.step
    const h = this.waterfall ? this.imageHeight(i) + CAPTION : this.step - GAP
    return { left: GAP + col * (this.w + GAP), top, h }
  }

  visit(top, bottom, fn) {
    if (!this.waterfall) {
      const end = Math.min(this.items.length, (Math.floor(bottom / this.step) + 1) * this.count)
      for (let i = Math.max(0, Math.floor(top / this.step) * this.count); i < end; i++) fn(i)
      return
    }
    for (const lane of this.lanes) {
      let lo = 0, hi = lane.length
      while (lo < hi) {
        const mid = (lo + hi) >>> 1
        if (this.tops[lane[mid]] < top) lo = mid + 1
        else hi = mid
      }
      for (let j = Math.max(0, lo - 1); j < lane.length && this.tops[lane[j]] <= bottom; j++) fn(lane[j])
    }
  }

  thumbEdge(i, h, dpr) {
    const height = h - CAPTION
    const ratio = this.ratios.get(this.items[i].id)
    // Cover scales the entire image before clipping it to the card (ratio = height / width).
    const longest = ratio ? Math.max(this.w, height, this.w * ratio, height / ratio)
                          : Math.max(this.w, height)
    const pixels = longest * dpr
    return pixels <= 512 ? 512 : pixels <= 768 ? 768 : 1024
  }

  render() {
    const {clientWidth: width, clientHeight: height} = this.scroll
    if (!width || !height) return
    // Keep the same card anchored across successive size changes and late ratio updates.
    if (this.scrollAnchor?.y !== this.scroll.scrollTop || this.pending != null) this.scrollAnchor = null
    if (this.dirty || width !== this.width) {
      this.layout(width)
      const anchor = this.scrollAnchor
      if (anchor) {
        const {top, h} = this.rect(anchor.i)
        this.scroll.scrollTop = top - (anchor.offset < 0 ? anchor.offset * h / anchor.h : anchor.offset)
        anchor.y = this.scroll.scrollTop
      }
    }
    if (this.pending != null) {
      const {top, h} = this.rect(this.pending)
      const y = this.scroll.scrollTop
      if (top < y || top + h > y + height) this.scroll.scrollTop = top - Math.max(GAP, (height - h) / 2)
      this.pending = null
    }
    const y = this.scroll.scrollTop
    const dpr = window.devicePixelRatio || 1
    const keep = new Set()
    let nearest
    this.visit(y - 400, y + height + 400, i => {
      const {left, top, h} = this.rect(i)
      if (top + h < y - 400) return
      if (!this.scrollAnchor && y > 0 && top + h > y && top < y + height &&
          (!nearest || Math.abs(top - y) < Math.abs(nearest.offset))) {
        nearest = {i, y, h, offset: top - y}
      }
      keep.add(i)
      const node = this.nodes.get(i) || this.createCard(i)
      node.style.cssText = `width:${this.w}px;height:${h}px;transform:translate(${left}px,${top}px)`
      const edge = this.thumbEdge(i, h, dpr)
      // Load new cards immediately, but defer upgrades during a drag and never downgrade.
      if (!node.thumbEdge || (!this.sizeTimer && edge > node.thumbEdge)) {
        const img = node.querySelector('img')
        if (img) {
          node.thumbEdge = edge
          img.src = `/thumb/${encodeURIComponent(this.items[i].id)}?edge=${edge}`
        }
      }
    })
    if (nearest) this.scrollAnchor = nearest
    for (const [i, node] of this.nodes) {
      // Keep the native drag source mounted until dragend, even when scrolled away.
      if (!keep.has(i) && node !== this.dragSource) {
        node.remove()
        this.nodes.delete(i)
      }
    }
    if (this.viewer.open) this.positionImage()
  }

  createCard(i) {
    const item = this.items[i]
    const node = document.createElement('div')
    node.className = 'lg-card'
    node.draggable = true
    node.dataset.index = i
    node.setAttribute('role', 'option')
    node.setAttribute('aria-selected', this.selected.has(i))
    node.innerHTML = `<div class="lg-thumb"><img decoding="async" draggable="false" alt="">
      <span class="lg-check">${icon('check')}</span>
      <span class="lg-heart" aria-label="已收藏" ${item.favorite ? '' : 'hidden'}>${icon('heart')}</span>
      </div><div class="lg-name"></div>`
    node.lastElementChild.textContent = filename(item)
    node.title = item.path
    const img = node.querySelector('img')
    img.onload = () => {
      if (this.nodes.get(i) !== node || !img.naturalWidth) return
      img.classList.add('lg-loaded')
      const ratio = img.naturalHeight / img.naturalWidth
      // Different thumbnail tiers can round the same aspect ratio differently.
      if (!this.ratios.has(item.id)) {
        this.ratios.set(item.id, ratio)
        if (this.waterfall) this.schedule(true)
        else if (this.thumbEdge(i, this.step - GAP, window.devicePixelRatio || 1) > node.thumbEdge) this.schedule()
      }
    }
    img.onerror = () => { img.replaceWith('无法加载') }
    this.nodes.set(i, node)
    this.stage.append(node)
    return node
  }

  commit(next, changed = next.size !== this.selected.size || [...next].some(i => !this.selected.has(i))) {
    this.selected = next
    for (const [i, node] of this.nodes) node.setAttribute('aria-selected', next.has(i))
    if (changed) this.notifySelection()
  }

  notifySelection() {
    this.notify([...this.selected].sort((a, b) => a - b).map(i => this.items[i]))
  }

  reveal(i) {
    this.pending = i < 0 ? null : i
    this.schedule()
  }

  choose(i, additive, range) {
    this.cursor = i
    const next = additive ? new Set(this.selected) : new Set()
    if (range && this.anchor >= 0) {
      for (let j = Math.min(i, this.anchor); j <= Math.max(i, this.anchor); j++) next.add(j)
    } else {
      this.anchor = i
      if (next.has(i)) next.delete(i)
      else next.add(i)
    }
    this.commit(next)
  }

  setCheckboxes(enabled) {
    this.root.classList.toggle('lg-checkboxes', enabled)
  }

  setupSelection(onContext) {
    const s = this.scroll
    s.addEventListener('contextmenu', e => {
      const card = e.target.closest('.lg-card')
      if (!card) return
      e.preventDefault()
      const i = Number(card.dataset.index)
      if (this.selected.has(i)) this.notifySelection()
      else this.choose(i, false, false)
      onContext?.(e)
    })
    s.addEventListener('keydown', e => {
      const ctrl = e.ctrlKey || e.metaKey
      if (ctrl && e.key.toLowerCase() === 'a') {
        e.preventDefault()
        this.commit(new Set(this.items.keys()))
      } else if (e.key === 'Escape') {
        this.stopDrag()
        this.clear()
      } else if (e.key === 'Enter' && this.cursor >= 0) {
        this.open(this.cursor)
      } else if (this.items.length && ['ArrowLeft', 'ArrowRight'].includes(e.key)) {
        e.preventDefault()
        const i = clamp(this.cursor + (e.key === 'ArrowLeft' ? -1 : 1), 0, this.items.length - 1)
        this.reveal(i)
        this.choose(i, false, e.shiftKey)
      }
    })
    s.addEventListener('dblclick', e => {
      const card = e.target.closest('.lg-card')
      if (card) this.open(Number(card.dataset.index))
    })
    let collapse
    s.addEventListener('click', e => {
      if (collapse && collapse === e.target.closest('.lg-card')) {
        this.choose(Number(collapse.dataset.index), false, false)
      }
      collapse = null
    })
    s.addEventListener('dragstart', () => { collapse = null })
    s.addEventListener('pointerdown', e => {
      if (e.button || !e.isPrimary) return
      collapse = null
      const bounds = s.getBoundingClientRect()
      if (e.clientX - bounds.left >= s.clientWidth) return
      s.focus({preventScroll: true})
      const card = e.target.closest('.lg-card')
      const ctrl = e.ctrlKey || e.metaKey
      if (card) {
        const i = Number(card.dataset.index)
        const additive = ctrl || !!e.target.closest('.lg-checkboxes .lg-check')
        if (!additive && !e.shiftKey && this.selected.has(i)) collapse = card
        else this.choose(i, additive, e.shiftKey)
        return
      }
      if (!ctrl && !e.shiftKey) this.clear()
      if (e.pointerType === 'touch') return
      s.setPointerCapture(e.pointerId)
      this.drag = {
        id: e.pointerId, base: this.selected, ctrl,
        x: e.clientX - bounds.left, y: e.clientY - bounds.top + s.scrollTop
      }
    })
    s.addEventListener('pointermove', e => {
      if (this.drag?.id !== e.pointerId) return
      this.drag.event = e
      if (!this.dragFrame) this.dragFrame = requestAnimationFrame(() => this.drawBox())
    })
    s.addEventListener('pointerup', e => {
      if (this.drag?.id !== e.pointerId) return
      if (this.drag.event) this.drawBox(true)
      this.stopDrag()
    })
    s.addEventListener('lostpointercapture', e => {
      if (this.drag?.id === e.pointerId) this.stopDrag()
    })
  }

  setupReorder(onReorder) {
    const s = this.scroll
    const line = document.createElement('div')
    line.className = 'lg-insert'
    line.hidden = true
    s.append(line)
    let ids, frame
    const leave = () => {
      cancelAnimationFrame(frame)
      line.hidden = true
    }
    this.endReorder = () => {
      leave()
      if (this.dragSource) this.schedule()
      this.dragSource = ids = null
    }
    s.addEventListener('dragstart', e => {
      const card = e.target.closest('.lg-card')
      if (!card) return
      const i = Number(card.dataset.index)
      if (!this.selected.has(i)) return e.preventDefault()
      this.dragSource = card
      ids = [...this.selected].sort((a, b) => a - b).map(j => String(this.items[j].id))
      e.dataTransfer.setData(IMAGE_TYPE, JSON.stringify(ids))
      e.dataTransfer.effectAllowed = 'move'
      const badge = document.createElement('div')
      badge.className = 'lg-drag-count'
      badge.textContent = `${ids.length} 张图片`
      this.root.append(badge)
      e.dataTransfer.setDragImage(badge, 0, 0)
      requestAnimationFrame(() => badge.remove())
    })
    s.addEventListener('dragend', this.endReorder)
    const internal = e => ids && e.dataTransfer.types.includes(IMAGE_TYPE) &&
      !e.dataTransfer.types.includes('Files')
    const indicate = (x, y) => {
      const bounds = s.getBoundingClientRect()
      const my = y - bounds.top
      const old = s.scrollTop
      s.scrollTop += clamp(my - 40, -16, 0) + clamp(my - s.clientHeight + 40, 0, 16)
      const {index, after} = this.dropPosition(x, y)
      const {left, top, h} = this.rect(index)
      const edge = left + (after ? this.w + GAP / 2 : -GAP / 2)
      line.style.cssText = `left:${edge}px;top:${top}px;height:${h}px`
      line.hidden = false
      if (old !== s.scrollTop) frame = requestAnimationFrame(() => indicate(x, y))
    }
    s.addEventListener('dragover', e => {
      if (!internal(e)) return
      e.preventDefault()
      e.dataTransfer.dropEffect = 'move'
      cancelAnimationFrame(frame)
      indicate(e.clientX, e.clientY)
    })
    s.addEventListener('dragleave', e => {
      if (!s.contains(e.relatedTarget)) leave()
    })
    s.addEventListener('drop', e => {
      if (!internal(e)) return
      e.preventDefault()
      const {index, after} = this.dropPosition(e.clientX, e.clientY)
      const moved = ids
      this.endReorder()
      onReorder?.(moved, String(this.items[index].id), after)
    })
  }

  dropPosition(x, y) {
    if (this.dirty) this.render()
    const bounds = this.stage.getBoundingClientRect()
    x = clamp(x - bounds.left, GAP, this.width - GAP)
    y = Math.max(GAP, y - bounds.top)
    // Include half the gutter on either side. Empty space past the cards appends.
    let index = this.items.length - 1, after = true
    this.visit(y - GAP, y + GAP, i => {
      const {left, top, h} = this.rect(i)
      if (y < top - GAP / 2 || y >= top + h + GAP / 2) return
      if (x < left - GAP / 2 || x >= left + this.w + GAP / 2) return
      index = i
      after = x >= left + this.w / 2
    })
    return {index, after}
  }

  stopDrag() {
    cancelAnimationFrame(this.dragFrame)
    this.dragFrame = this.drag = null
    this.box.hidden = true
  }

  drawBox(final = false) {
    if (!final) this.dragFrame = null
    const {event, x, y, base, ctrl} = this.drag
    const s = this.scroll
    const bounds = s.getBoundingClientRect()
    const mx = clamp(event.clientX - bounds.left, 0, s.clientWidth)
    const my = clamp(event.clientY - bounds.top, 0, s.clientHeight)
    const old = s.scrollTop
    if (!final) s.scrollTop += Math.min(0, my - 24) + Math.max(0, my - s.clientHeight + 24)
    if (old !== s.scrollTop) this.dragFrame = requestAnimationFrame(() => this.drawBox())
    const left = Math.min(x, mx), right = Math.max(x, mx)
    const top = Math.min(y, my + s.scrollTop), bottom = Math.max(y, my + s.scrollTop)
    this.box.hidden = false
    this.box.style.cssText = `left:${left}px;top:${top}px;width:${right-left}px;height:${bottom-top}px`
    if (this.dirty) this.render()
    const next = new Set(base)
    this.visit(top, bottom, i => {
      const r = this.rect(i)
      if (r.left > right || r.left + this.w < left || r.top > bottom || r.top + r.h < top) return
      if (ctrl && base.has(i)) next.delete(i)
      else next.add(i)
      this.cursor = i
    })
    this.anchor = this.cursor
    this.commit(next)
  }

  setupPreview() {
    const viewer = this.viewer = document.createElement('dialog')
    viewer.className = 'lg-viewer'
    viewer.setAttribute('aria-label', '图片预览')
    const button = (action, label) => `<button type="button" data-action="${action}" title="${label}" aria-label="${label}">${icon(action)}</button>`
    viewer.innerHTML = `
      <div class="lg-bar"><span class="lg-name"></span><span class="lg-counter"></span>${button('close','关闭 (Esc)')}</div>
      <div class="lg-canvas"><span></span></div>
      ${button('prev','上一张 (←)')}${button('next','下一张 (→)')}
      <div class="lg-tools">${button('minus','缩小')}<button type="button" data-action="actual" title="原始大小">100%</button>${button('plus','放大')}${button('fit','适应窗口')}</div>`
    this.root.append(viewer)
    const canvas = this.canvas = viewer.querySelector('.lg-canvas')
    // Pointer capture can retarget an image click to the canvas while zoomed.
    let blankPress
    viewer.addEventListener('pointerdown', e => {
      blankPress = !e.button && e.isPrimary && !e.target.closest('img, button') ? e : null
    })
    viewer.addEventListener('pointermove', e => {
      if (blankPress && Math.hypot(e.clientX - blankPress.clientX, e.clientY - blankPress.clientY) > 4) {
        blankPress = null
      }
    })
    viewer.addEventListener('click', e => {
      switch (e.target.closest('button')?.dataset.action) {
        case 'close': viewer.close(); break
        case 'prev': this.move(-1); break
        case 'next': this.move(1); break
        case 'plus': this.zoom(1.25); break
        case 'minus': this.zoom(.8); break
        case 'actual': this.scale = 1; this.positionImage(); break
        case 'fit': this.scale = 0; this.positionImage(); break
        default:
          if (blankPress && !e.target.closest('img, button')) viewer.close()
      }
      blankPress = null
    })
    viewer.addEventListener('keydown', e => {
      if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
        e.preventDefault()
        this.move(e.key === 'ArrowLeft' ? -1 : 1)
      } else if (e.key === 'Escape') {
        e.preventDefault()
        viewer.close()
      }
      e.stopPropagation()
    })
    viewer.addEventListener('close', () => {
      if (viewer.open) return
      this.image?.remove()
      this.image = null
      this.scroll.focus({preventScroll: true})
    })
    canvas.addEventListener('wheel', e => {
      e.preventDefault()
      blankPress = null
      const rect = canvas.getBoundingClientRect()
      this.zoom(e.deltaY > 0 ? .85 : 1/.85, e.clientX - rect.left - rect.width/2, e.clientY - rect.top - rect.height/2)
    }, {passive: false})
    canvas.addEventListener('dblclick', () => {
      this.scale = this.scale ? 0 : 1
      this.positionImage()
    })
    let pan
    canvas.addEventListener('pointerdown', e => {
      if (e.button || !this.scale) return
      canvas.setPointerCapture(e.pointerId)
      pan = {x: e.clientX - this.dx, y: e.clientY - this.dy}
    })
    canvas.addEventListener('pointermove', e => {
      if (!pan || !canvas.hasPointerCapture(e.pointerId)) return
      this.dx = e.clientX - pan.x
      this.dy = e.clientY - pan.y
      this.positionImage()
    })
  }

  move(delta) {
    const i = this.current + delta
    if (!this.items[i]) return
    this.open(i)
    this.reveal(i)
    this.choose(i, false, false)
  }

  open(i) {
    this.current = i
    const item = this.items[i], v = this.viewer
    if (!v.open) v.showModal()
    v.querySelector('.lg-name').textContent = filename(item)
    v.querySelector('.lg-counter').textContent = `${i+1} / ${this.items.length}`
    v.querySelector('[data-action=prev]').disabled = i === 0
    v.querySelector('[data-action=next]').disabled = i === this.items.length - 1
    this.image?.remove()
    this.scale = this.dx = this.dy = 0
    const img = this.image = new Image()
    const status = this.canvas.firstElementChild
    status.textContent = '加载中…'
    img.draggable = false
    img.alt = ''
    img.style.visibility = 'hidden'
    img.onload = () => {
      if (this.image !== img) return
      status.textContent = ''
      this.positionImage()
      img.style.visibility = 'visible'
    }
    img.onerror = () => {
      if (this.image === img) status.textContent = '无法加载图片'
    }
    this.canvas.append(img)
    img.src = `/preview/${encodeURIComponent(item.id)}`
  }

  zoom(factor, x = 0, y = 0) {
    if (!this.image?.naturalWidth || !Number.isFinite(factor)) return
    const old = this.scale || this.fit
    const scale = clamp(old * factor, Math.min(this.fit, .05), 16)
    this.dx = x + (this.dx - x) * scale / old
    this.dy = y + (this.dy - y) * scale / old
    this.scale = scale
    this.positionImage()
  }

  positionImage() {
    const img = this.image
    if (!img?.naturalWidth) return
    const w = this.canvas.clientWidth, h = this.canvas.clientHeight
    this.fit = Math.min(1, w / img.naturalWidth, h / img.naturalHeight)
    const scale = this.scale || this.fit
    const x = Math.max(0, (img.naturalWidth * scale - w) / 2)
    const y = Math.max(0, (img.naturalHeight * scale - h) / 2)
    this.dx = clamp(this.dx, -x, x)
    this.dy = clamp(this.dy, -y, y)
    img.style.transform = `translate(${this.dx}px,${this.dy}px) scale(${scale})`
    this.viewer.querySelector('[data-action=actual]').textContent = `${Math.round(scale * 100)}%`
  }
}
