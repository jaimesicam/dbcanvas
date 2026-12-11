// tarview — read a .tar.gz in the browser, for the pt-stalk file viewer. The archive is
// already on hand (the file that was uploaded, or a kept capture's download), so the viewer
// needs no server endpoint: the browser's own gzip decoder streams it and the tar headers are
// parsed here. Each member keeps at most `limit` bytes; the rest is skipped without being
// held, so a 3 GB collector file does not take the tab down with it.

export async function readTarGz(blob, limit = 8 << 20) {
  const stream = blob.stream().pipeThrough(new DecompressionStream('gzip'))
  const reader = stream.getReader()
  const files = []
  let buf = new Uint8Array(0)
  let cur = null // { name, size, left, parts, kept }
  let pad = 0
  let done = false
  let cut = ''

  const take = (n) => { const out = buf.subarray(0, n); buf = buf.subarray(n); return out }
  const str = (b, off, len) => {
    let s = ''
    for (let i = off; i < off + len && b[i]; i++) s += String.fromCharCode(b[i])
    return s
  }

  for (;;) {
    // Feed.
    if (!done) {
      try {
        const { value, done: d } = await reader.read()
        if (d) done = true
        else {
          const nb = new Uint8Array(buf.length + value.length)
          nb.set(buf); nb.set(value, buf.length); buf = nb
        }
      } catch (e) { done = true; cut = String(e?.message || e) }
    }
    // Drain.
    for (;;) {
      if (cur) {
        if (cur.left === 0) {
          const data = concat(cur.parts, cur.kept)
          files.push({ name: cur.name, size: cur.size, data, clipped: cur.size > data.length })
          cur = null
          continue
        }
        if (buf.length === 0) break
        const n = Math.min(cur.left, buf.length)
        const chunk = take(n)
        cur.left -= n
        if (cur.kept < limit) {
          const k = Math.min(limit - cur.kept, chunk.length)
          cur.parts.push(chunk.slice(0, k)); cur.kept += k
        }
        continue
      }
      if (pad > 0) {
        if (buf.length === 0) break
        const n = Math.min(pad, buf.length); take(n); pad -= n
        continue
      }
      if (buf.length < 512) break
      const h = take(512)
      if (h.every((x) => x === 0)) continue
      const name = (str(h, 345, 155) ? str(h, 345, 155) + '/' : '') + str(h, 0, 100)
      const size = parseInt(str(h, 124, 12).trim() || '0', 8) || 0
      const type = String.fromCharCode(h[156] || 48)
      pad = (512 - (size % 512)) % 512
      if (type === '0' || type === '\0') cur = { name, size, left: size, parts: [], kept: 0 }
      else { pad += size } // skip directories, links, pax headers
    }
    if (done && (buf.length < 512 || cut)) break
  }
  if (cur) {
    const data = concat(cur.parts, cur.kept)
    files.push({ name: cur.name, size: cur.size, data, clipped: true })
    cut = cut || 'archive ends in the middle of ' + cur.name
  }
  return { files, cut }
}

function concat(parts, n) {
  const out = new Uint8Array(n)
  let o = 0
  for (const p of parts) { out.set(p, o); o += p.length }
  return out
}

// The suffix pt-stalk gives a file: "2026_12_11_10_49_18-mysqladmin" → "mysqladmin".
export function suffixOf(name) {
  const base = name.split('/').pop()
  const m = base.match(/^\d{4}_\d\d_\d\d_\d\d_\d\d_\d\d-(.*)$/)
  return m ? m[1] : base
}
