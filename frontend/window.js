const maximise = document.getElementById('maximise')
const [expandIcon, restoreIcon] = maximise.querySelectorAll('svg')

document.getElementById('minimise').onclick = () => window.runtime.WindowMinimise()
maximise.onclick = () => window.runtime.WindowToggleMaximise()
document.getElementById('quit').onclick = () => window.runtime.Quit()

document.addEventListener('dblclick', ({ target }) => {
  if (!target.closest('#workspace > header, .brand')) return
  if (getComputedStyle(target).getPropertyValue('--wails-draggable').trim() !== 'drag') return
  maximise.click()
})

async function syncMaximise() {
  if (!window.runtime?.WindowIsMaximised) return
  const expanded = await window.runtime.WindowIsMaximised()
  expandIcon.toggleAttribute('hidden', expanded)
  restoreIcon.toggleAttribute('hidden', !expanded)
  maximise.title = expanded ? '还原' : '最大化'
  maximise.setAttribute('aria-label', maximise.title)
}

let resizeTimer
window.addEventListener('resize', () => {
  clearTimeout(resizeTimer)
  resizeTimer = setTimeout(syncMaximise, 80)
})
syncMaximise()

const sidebar = document.getElementById('sidebar')
const resizer = document.getElementById('sidebar-resizer')
const widthKey = 'localsnap.sidebarWidth'
const minWidth = 176
const maxWidth = 480
const minWorkspace = 560
let preferredWidth = null
let drag = null

try {
  const saved = Number(localStorage.getItem(widthKey))
  if (Number.isInteger(saved) && saved >= minWidth && saved <= maxWidth) preferredWidth = saved
} catch {
  // Storage may be unavailable in the webview.
}

function saveWidth() {
  try {
    if (preferredWidth === null) localStorage.removeItem(widthKey)
    else localStorage.setItem(widthKey, String(preferredWidth))
  } catch {
    // Keep the in-memory preference for this session.
  }
}

function widthLimit() {
  return Math.max(minWidth, Math.min(maxWidth, window.innerWidth - minWorkspace))
}

// A narrower window limits the displayed width, not the user's preference.
function renderWidth() {
  const limit = widthLimit()
  const width = preferredWidth === null ? null : Math.min(preferredWidth, limit)
  if (width === null) document.body.style.removeProperty('--sidebar-width')
  else document.body.style.setProperty('--sidebar-width', `${width}px`)
  resizer.setAttribute('aria-valuemax', limit)
  resizer.setAttribute('aria-valuenow', width ?? sidebar.offsetWidth)
}

function adjustWidth(width) {
  preferredWidth = Math.max(minWidth, Math.min(widthLimit(), Math.round(width)))
  renderWidth()
}

resizer.setAttribute('aria-valuemin', minWidth)
window.addEventListener('resize', renderWidth)
renderWidth()

resizer.addEventListener('pointerdown', event => {
  if (drag || !event.isPrimary || event.button !== 0) return
  resizer.setPointerCapture(event.pointerId)
  drag = { id: event.pointerId, x: event.clientX, width: sidebar.offsetWidth, moved: false }
  resizer.classList.add('dragging')
})

resizer.addEventListener('pointermove', event => {
  if (event.pointerId !== drag?.id) return
  const delta = event.clientX - drag.x
  if (!delta && !drag.moved) return
  drag.moved = true
  adjustWidth(drag.width + delta)
})

// Pointer up and cancellation both release capture.
resizer.addEventListener('lostpointercapture', event => {
  if (event.pointerId !== drag?.id) return
  if (drag.moved) saveWidth()
  drag = null
  resizer.classList.remove('dragging')
})

resizer.addEventListener('dblclick', () => {
  preferredWidth = null
  renderWidth()
  saveWidth()
})

resizer.addEventListener('keydown', event => {
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
  event.preventDefault()
  adjustWidth(sidebar.offsetWidth + (event.key === 'ArrowRight' ? 8 : -8))
  saveWidth()
})
