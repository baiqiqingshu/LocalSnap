const maximise = document.getElementById('maximise')
const [expandIcon, restoreIcon] = maximise.querySelectorAll('svg')

document.getElementById('minimise').onclick = () => window.runtime.WindowMinimise()
maximise.onclick = () => window.runtime.WindowToggleMaximise()
document.getElementById('quit').onclick = () => window.runtime.Quit()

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
