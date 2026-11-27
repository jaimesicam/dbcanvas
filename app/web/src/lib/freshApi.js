// Every same-origin /api/ request skips the browser's HTTP cache.
//
// The server now marks /api/ responses no-store (app/nostore.go), but a browser that was
// running DBCanvas before that may still hold answers it kept on its own — a 410 for a
// stack id among them. Stack ids start again at 1 when the data folder is replaced, so an
// old "stack 4 was deleted" would keep answering for a new stack 4. `cache: 'no-store'`
// goes to the server every time and never reads those leftovers. A caller that asks for
// a cache mode of its own keeps it.

let installed = false

function sameOriginApi(u) {
  try {
    const url = new URL(u, location.href)
    return url.origin === location.origin && url.pathname.startsWith('/api/')
  } catch {
    return false
  }
}

export function installFreshApiTransport() {
  if (installed || typeof window === 'undefined' || !window.fetch) return
  installed = true
  const origFetch = window.fetch.bind(window)
  window.fetch = (input, init = {}) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input?.url
    if (url && sameOriginApi(url) && init.cache === undefined) {
      init = { ...init, cache: 'no-store' }
    }
    return origFetch(input, init)
  }
}
