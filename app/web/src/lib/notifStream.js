// The live notifications of one browser. A stream stays open for as long as its tab does, and a
// browser allows six connections to one address over HTTP/1.1: with a stream in every tab the sixth
// tab leaves none for anything else, and every page waits. So one tab holds the stream and passes
// what comes on to the others; when it closes, the next one takes over.
const URL = '/api/notifications/stream'
const NAME = 'dbcanvas-notifications'

export function followNotifications(onData, env = globalThis) {
  const { EventSource, BroadcastChannel, navigator, AbortController } = env
  let es = null
  const open = (pass) => {
    es = new EventSource(URL)
    es.onmessage = (e) => { onData(e.data); pass?.(e.data) }
  }
  // Web Locks exist on https and on this very machine only: elsewhere each tab has its own stream.
  if (!navigator?.locks || !BroadcastChannel) {
    open()
    return () => es?.close()
  }
  const ch = new BroadcastChannel(NAME)
  ch.onmessage = (e) => onData(e.data)
  const gone = new AbortController()
  let release = () => {}
  navigator.locks.request(NAME, { signal: gone.signal }, () => new Promise((done) => {
    if (gone.signal.aborted) return done()
    release = done
    open((data) => ch.postMessage(data))
  })).catch(() => {}) // aborted while it waited for its turn
  return () => { gone.abort(); es?.close(); ch.close(); release() }
}
