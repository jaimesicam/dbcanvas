// coreUpload.js — sending a core to POST /api/gdb/cores/upload in pieces (app/coreupload.go).
//
// A core is gigabytes, so it goes as raw pieces of 32 MiB, each saying which file it is and
// where it starts: a broken connection costs one piece, not the upload. After a failure the
// server is asked what arrived and the piece is sent again from there (four tries, waiting
// longer each time). A finished upload with the same file names can be resumed later from
// its record (`received`).

const PIECE = 32 << 20

// The server's key for a sent file: the part, or options--<name> for an option file.
export function uploadKey(part, name) {
  if (part !== 'options') return part
  let n = String(name || '').split(/[\\/]/).pop().replace(/[^A-Za-z0-9._-]/g, '-')
  if (!n || n.startsWith('.')) n = 'option-file'
  return `options--${n.slice(0, 80)}`
}

function sendPiece(query, blob, { onProgress, signal }) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) { const e = new Error('Cancelled'); e.aborted = true; reject(e); return }
    const xhr = new XMLHttpRequest()
    xhr.open('POST', `/api/gdb/cores/upload?${query}`)
    xhr.withCredentials = true
    xhr.setRequestHeader('Content-Type', 'application/octet-stream')
    xhr.upload.onprogress = (ev) => onProgress?.(ev.loaded)
    const fail = (msg, status, data) => { const e = new Error(msg); e.status = status; e.data = data; reject(e) }
    xhr.onload = () => {
      let data = null
      try { data = JSON.parse(xhr.responseText) } catch { /* not JSON */ }
      if (xhr.status >= 200 && xhr.status < 300) resolve(data)
      else fail((data && data.error) || `Upload failed (${xhr.status})`, xhr.status, data)
    }
    xhr.onerror = () => fail('The connection to the server was lost.', 0)
    xhr.onabort = () => { const e = new Error('Cancelled'); e.aborted = true; reject(e) }
    signal?.addEventListener('abort', () => xhr.abort(), { once: true })
    xhr.send(blob)
  })
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

// uploadCore sends files ([{ part, file }]) and the fields (product, version, os, osVersion)
// and asks the server to finish. onProgress(sent, total); onId(id) once the server named the
// upload. resume: an unfinished upload's record, to continue from what it received. Resolves
// with the upload's record (state queued: the job runs on).
export async function uploadCore({ files, fields = {}, onProgress, onId, signal, resume, status }) {
  let id = resume?.id || ''
  const total = files.reduce((n, f) => n + f.file.size, 0)
  let before = 0
  let rec = null
  for (let i = 0; i < files.length; i++) {
    const { part, file } = files[i]
    const key = uploadKey(part, file.name)
    let off = Math.min(resume?.received?.[key] || 0, file.size)
    let tries = 0
    const lastFile = i === files.length - 1
    for (;;) {
      const end = Math.min(off + PIECE, file.size)
      const last = end >= file.size
      const q = new URLSearchParams({ part, name: file.name, offset: String(off) })
      if (id) q.set('upload', id)
      if (last) q.set('done', '1')
      if (last && lastFile) {
        q.set('finish', '1')
        for (const [k, v] of Object.entries(fields)) if (v) q.set(k, v)
      }
      try {
        rec = await sendPiece(q.toString(), file.slice(off, end), { signal, onProgress: (n) => onProgress?.(before + off + n, total) })
        if (!id && rec?.id) { id = rec.id; onId?.(id) }
        off = rec?.received?.[key] ?? end
        tries = 0
        if (last) break
      } catch (e) {
        if (e.aborted || signal?.aborted) throw e
        // 409: the server says where to resume; 413 and 4xx other than a broken piece: stop.
        const told = e.data?.upload?.received?.[key]
        if (e.status === 409 && told != null && told !== off) { off = told; continue }
        if (e.status && e.status < 500 && !(e.status === 400 && /connection broke/.test(e.message))) throw e
        if (++tries > 4) throw e
        await sleep(1000 * 2 ** tries)
        if (id && status) {
          try { const st = await status(id); if (st?.received?.[key] != null) off = st.received[key] } catch { /* ask again next time */ }
        }
      }
    }
    before += file.size
    onProgress?.(before, total)
  }
  return rec
}
