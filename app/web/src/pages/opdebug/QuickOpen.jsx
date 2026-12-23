import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { rankFiles, rankFuncs, lineAsk, funcLabel, funcMarker, placeMarker, whyNoMarkers, readRecent, baseName, dirName } from '../../lib/opdFind.js'
import SearchPane from './SearchPane.jsx'
import { useSourceApi, useLoad, Overlay, Lit, PlaceButtons, Choice, Key, moveIn } from './findBits.jsx'

// QuickOpen: one dialog to go to a file (Ctrl/Cmd+P) or to a function (Ctrl/Cmd+Shift+O) from a few
// letters of its name. "upgrade.go:209" goes to the line, "@" at the front asks for functions. A
// function can be traced or stopped at from here, without opening it.
//
//   ctx, onClose, q
//   mode: 'file' | 'func' | 'text' (search in the source) | 'line' (of the file that is open)

const MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '')
const alt = MAC ? '⌥' : 'Alt+'

const startOf = (m) => (m === 'func' || m === 'text' ? m : 'file')
const TITLE = { file: 'Go to a file', func: 'Go to a function', text: 'Search in the source' }

export default function QuickOpen({ ctx, mode: first = 'file', q: asked = '', onClose }) {
  const api = useSourceApi(ctx)
  const file = ctx.file || ctx.place?.file || ''
  const [mode, setMode] = useState(startOf(first))
  const [text, setText] = useState(asked || (first === 'line' ? ':' : ''))
  const [withDeps, setWithDeps] = useState(false)
  const [at, setAt] = useState(0)
  const field = useRef(null)
  const list = useRef(null)
  useEffect(() => { setMode(startOf(first)) }, [first])
  const { q, line } = mode === 'file' ? lineAsk(text) : { q: text.trim(), line: 0 }
  useEffect(() => { setAt(0) }, [text, mode, withDeps])

  const own = useLoad(api && mode === 'file' ? () => api.files() : null, [api, mode], { fresh: 'own' })
  const deps = useLoad(api && mode === 'file' && withDeps ? () => api.files('deps') : null, [api, mode, withDeps], { fresh: 'deps' })
  const funcs = useLoad(api && mode === 'func' ? () => (q || !file ? api.funcs(q) : api.outline(file).then((o) => o.funcs)) : null, [api, mode, q, file], { wait: q ? 90 : 0, fresh: 'funcs' })
  const recent = useMemo(() => readRecent(ctx.src), [ctx.src])
  const all = useMemo(() => [...(own.data || []), ...(withDeps ? deps.data || [] : [])], [own.data, deps.data, withDeps])
  const rows = useMemo(() => {
    if (mode === 'func') {
      const got = funcs.data || []
      return q ? rankFuncs(q, got, 80) : got.slice(0, 80).map((item) => ({ item, hits: [] }))
    }
    if (!q) { const have = new Set(all); const r = recent.filter((f) => have.has(f)); return [...r, ...all.filter((f) => !r.includes(f))].slice(0, 60).map((item, i) => ({ item, hits: [], recent: i < r.length })) }
    return rankFiles(q, all, recent, 80)
  }, [mode, q, all, recent, funcs.data])
  const cur = Math.min(at, rows.length - 1)
  useEffect(() => { list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' }) }, [cur, rows])

  const pick = (row) => {
    if (!row && line && file) { onClose(); ctx.goto({ file: file, line }); return }
    if (!row) return
    onClose()
    if (mode === 'func') ctx.goto({ file: row.item.file, line: row.item.line, func: row.item.spec })
    else ctx.goto({ file: !q && line && file ? file : row.item, ...(line ? { line } : {}) })
  }
  const mark = async (kind) => { const f = rows[cur]?.item; if (f && !whyNoMarkers(ctx)) await placeMarker(ctx, funcMarker(kind, f), f.name) }
  const swap = (m) => { setMode(m); field.current?.focus() }
  const key = (e) => {
    const mod = e.metaKey || e.ctrlKey
    if (mod && !e.altKey && e.key.toLowerCase() === 'p' && !e.shiftKey) { e.preventDefault(); e.stopPropagation(); swap('file'); return }
    if (mod && !e.altKey && e.key.toLowerCase() === 'o' && e.shiftKey) { e.preventDefault(); e.stopPropagation(); swap('func'); return }
    if (mod && !e.altKey && e.key.toLowerCase() === 'f' && e.shiftKey) { e.preventDefault(); e.stopPropagation(); setMode('text'); return }
    if (mode === 'func' && e.altKey && !mod && (e.code === 'KeyT' || e.code === 'KeyS')) { e.preventDefault(); mark(e.code === 'KeyT' ? 'trace' : 'stop'); return }
    if (e.target !== field.current || e.nativeEvent?.isComposing) return
    if (e.key === 'Enter') { e.preventDefault(); pick(rows[cur]); return }
    if (e.key === 'Home' || e.key === 'End') return // these belong to the field
    const to = moveIn(e.key, cur, rows.length)
    if (to >= 0 && !mod && !e.altKey) { e.preventDefault(); setAt(to) }
  }
  const change = (v) => { if (mode === 'file' && v.startsWith('@')) { setMode('func'); setText(v.slice(1)) } else setText(v) }
  const load = mode === 'func' ? funcs : own.error ? own : withDeps && deps.error ? deps : { ...own, busy: own.busy || (withDeps && deps.busy) }
  const why = whyNoMarkers(ctx)
  const choice = <Choice label="What to look for" value={mode} onChange={swap} options={[['file', 'File', `${MAC ? '⌘' : 'Ctrl+'}P`], ['func', 'Function', MAC ? '⌘⇧O' : 'Ctrl+Shift+O'], ['text', 'Text', MAC ? '⌘⇧F' : 'Ctrl+Shift+F']]} />

  if (mode === 'text') {
    return (
      <Overlay label={TITLE.text} onClose={onClose} wide="max-w-3xl">
        <div onKeyDown={key} className="flex min-h-0 flex-col">
          <div className="flex shrink-0 justify-end border-b px-3 py-2">{choice}</div>
          <SearchPane ctx={{ ...ctx, goto: (p) => { onClose(); ctx.goto(p) } }} className="h-[60vh] rounded-none border-0" />
        </div>
      </Overlay>
    )
  }
  return (
    <Overlay label={TITLE[mode]} onClose={onClose}>
      <div onKeyDown={key} className="flex min-h-0 flex-1 flex-col">
        <div className="flex shrink-0 items-center gap-2 border-b px-3">
          <Icon.Search size={16} className="shrink-0 text-muted" />
          <input ref={field} data-first autoFocus role="combobox" aria-expanded="true" aria-controls="opd-quick" aria-activedescendant={rows.length ? `qo-${cur}` : undefined} value={text} onChange={(e) => change(e.target.value)}
            aria-label={mode === 'func' ? 'Name of a function' : 'Name of a file'} placeholder={mode === 'func' ? 'A function, for example smartUp' : 'A file, for example pxcup, or upgrade.go:209'}
            className="w-full min-w-0 bg-transparent py-3 text-sm text-fg outline-none placeholder:text-muted" />
          {choice}
        </div>
        <div ref={list} id="opd-quick" role="listbox" aria-label={mode === 'func' ? 'Functions' : 'Files'} className="min-h-0 flex-1 overflow-y-auto p-1">
          {!rows.length && <p role="status" className="px-3 py-6 text-center text-sm text-muted">{load.error ? <span className="text-danger">{load.error}</span> : load.busy ? 'Looking…' : line && !q && file ? `Enter goes to line ${line} of ${baseName(file)}.` : mode === 'func' ? 'No function has these letters in this order.' : 'No file has these letters in this order.'}</p>}
          {rows.map((row, i) => {
            const f = row.item
            const isFunc = mode === 'func'
            const label = isFunc ? funcLabel(f) : baseName(f)
            const cut = isFunc ? 0 : f.length - label.length
            return (
              <div key={isFunc ? `${f.spec}-${f.file}-${f.line}` : f} role="presentation" className={`flex items-center rounded-lg pr-1 ${i === cur ? 'bg-primary/15' : 'hover:bg-surface2'}`}>
                <div id={`qo-${i}`} role="option" aria-selected={i === cur} onClick={() => pick(row)} title={isFunc ? `${f.spec}\n${f.file}:${f.line}${f.doc ? `\n${f.doc}` : ''}` : f} className="flex min-w-0 flex-1 cursor-pointer items-baseline gap-2 px-2.5 py-1.5">
                  <span className="shrink-0 font-mono text-xs text-fg"><Lit text={label} hits={row.hits.filter((h) => h >= cut).map((h) => h - cut)} /></span>
                  <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted">{isFunc ? `${f.file}:${f.line}` : cut ? <Lit text={dirName(f).length + 1 === cut ? f.slice(0, cut - 1) : f.slice(0, cut)} hits={row.hits.filter((h) => h < cut)} /> : ''}</span>
                  {row.recent && <span className="shrink-0 text-[10px] text-muted">recent</span>}
                </div>
                {isFunc && <PlaceButtons ctx={ctx} marker={(k) => funcMarker(k, f)} name={f.name} tab={-1} short />}
              </div>
            )
          })}
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-t px-3 py-2 text-[11px] text-muted">
          <span><Key>↑</Key> <Key>↓</Key> choose</span><span><Key>Enter</Key> open</span>
          {mode === 'func' ? (why ? <span className="ml-auto">{why}</span> : <><span><Key>{alt}T</Key> trace it</span><span><Key>{alt}S</Key> stop there</span></>)
            : <label className="ml-auto flex cursor-pointer items-center gap-1.5"><input type="checkbox" checked={withDeps} onChange={(e) => setWithDeps(e.target.checked)} /> Dependencies too</label>}
        </div>
      </div>
    </Overlay>
  )
}
