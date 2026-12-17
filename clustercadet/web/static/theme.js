'use strict';
// theme.js sets data-theme (light or dark) on <html> before the page paints. Cluster Cadet
// follows DBCanvas: a ?theme= parameter wins; else the theme of the DBCanvas page around it
// (the same origin: the parent frame, or for a pop-out the window that opened it), followed
// as it changes; else a dbcanvas:theme message; else the operating system's setting.
(function () {
  const root = document.documentElement
  const ok = (t) => t === 'light' || t === 'dark'
  const asked = new URLSearchParams(location.search).get('theme')
  const media = window.matchMedia ? matchMedia('(prefers-color-scheme: dark)') : null
  let told = ''
  function host () {
    const ws = []
    if (window.parent !== window) ws.push(window.parent)
    if (window.opener) ws.push(window.opener)
    for (const w of ws) {
      try { if (ok(w.document.documentElement.getAttribute('data-theme'))) return w.document } catch (e) { /* another origin */ }
    }
    return null
  }
  function pick () {
    if (ok(asked)) return asked
    const d = host()
    if (d) return d.documentElement.getAttribute('data-theme')
    if (ok(told)) return told
    return media && media.matches ? 'dark' : 'light'
  }
  function apply () { const t = pick(); if (root.getAttribute('data-theme') !== t) root.setAttribute('data-theme', t) }
  apply()
  const d = host()
  if (d && window.MutationObserver) new MutationObserver(apply).observe(d.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  if (media && media.addEventListener) media.addEventListener('change', apply)
  addEventListener('message', (ev) => {
    if (ev.origin === location.origin && ev.data && ev.data.type === 'dbcanvas:theme' && ok(ev.data.theme)) { told = ev.data.theme; apply() }
  })
})()
