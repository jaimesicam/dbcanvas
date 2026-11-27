// route.js — the address. The URL hash is "<page>" or "<page>/<section>": the page picks what
// the main area shows, and the section is the page's own to read (Settings opens on one of its
// tabs with #settings/access). Routing looks at the page only, so a section never names a page
// that does not exist.

const currentHash = () => (typeof location === 'undefined' ? '' : location.hash)

export function hashPage(hash = currentHash()) {
  return hash.replace(/^#/, '').split('/')[0]
}

export function hashSection(hash = currentHash()) {
  const [, ...rest] = hash.replace(/^#/, '').split('/')
  return rest.join('/')
}
