import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { inputCls } from '../../components/ui.jsx'
import { outlineRows, funcAt, funcMarker, funcLabel, recvOf, baseName } from '../../lib/opdFind.js'
import Versions from './Versions.jsx'
import { useSourceApi, useLoad, LongList, moveIn, Failed, PlaceButtons, CloseButton, smallBtn } from './findBits.jsx'

// Outline: the types and functions of the file that is open, methods under their type. One function
// can be picked to see who calls it and what it calls, one level each way.
//
//   ctx, file, line     line: where the reader is; its function is marked
//   onVersions(func)    the same function in another release; without it the comparison opens over the page

const ROW = 24
const SIGN = { type: ['T', 'text-info', 'type'], method: ['m', 'text-primary', 'method'], func: ['ƒ', 'text-primary', 'function'] }

// CallList is one direction of the calls of a function.
export function CallList({ title, list, none, onGo }) {
  return (
    <div>
      <p className="px-3 pb-0.5 pt-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted">{title} ({list.length})</p>
      {!list.length && <p className="px-3 text-[11px] text-muted">{none}</p>}
      {list.map((f, i) => (
        <button key={`${f.spec}-${f.file}-${f.line}-${i}`} type="button" disabled={!f.file} onClick={() => onGo(f)} title={[f.spec, f.file ? `${f.file}:${f.line}` : 'not in the operator’s own code'].join('\n')}
          className="flex h-6 w-full items-center gap-1.5 px-3 text-left font-mono text-[11px] text-fg hover:bg-surface2 disabled:text-muted disabled:hover:bg-transparent">
          <span className="max-w-[60%] shrink-0 truncate">{f.name}</span>
          {recvOf(f.spec) && <span className="min-w-0 truncate text-[10px] text-muted">{recvOf(f.spec)}</span>}
          {f.approx && <span className="shrink-0 font-sans text-[10px] text-warning" title="Called through an interface: this is one type it may be">may be</span>}
          {f.file && <span className="ml-auto shrink-0 text-[10px] text-muted">{baseName(f.file)}:{f.line}</span>}
        </button>
      ))}
    </div>
  )
}

export function Calls({ ctx, func, onClose, onVersions }) {
  const api = useSourceApi(ctx)
  const r = useLoad(api ? () => api.callers(func.spec) : null, [api, func.spec], { fresh: func.spec })
  const go = (f) => ctx.goto({ file: f.file, line: f.line, func: f.spec })
  return (
    <div className="flex max-h-[55%] shrink-0 flex-col border-t" role="region" aria-label={`Calls of ${func.name}`}>
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b px-3 py-1.5">
        <span className="min-w-0 flex-1 basis-40 truncate font-mono text-[11px] font-semibold text-fg" title={func.spec}>{func.name}</span>
        <PlaceButtons ctx={ctx} marker={(k) => funcMarker(k, func)} name={func.name} short />
        {onVersions && <button type="button" className={smallBtn} title="The same function in another release of the operator" onClick={() => onVersions(func.spec)}><Icon.Split size={12} /> Releases</button>}
        <CloseButton onClose={onClose} />
      </div>
      <div className="min-h-0 overflow-auto pb-2">
        {func.doc && <p className="px-3 pt-1.5 text-[11px] text-muted">{func.doc}</p>}
        {r.error ? <Failed what="The calls could not be read:" error={r.error} onRetry={r.retry} /> : !r.data ? <p className="px-3 py-2 text-[11px] text-muted">Reading…</p> : (
          <>
            <CallList title="Called by" list={r.data.callers} none="Nothing in the operator calls it by name. The framework may call it." onGo={go} />
            <CallList title="Calls" list={r.data.calls} none="It calls nothing of the operator." onGo={go} />
            <p className="px-3 pt-2 text-[11px] text-muted"><span className="font-semibold">Approximate.</span> Read from the code without running it: a call through an interface can be missing, or show a type that is not the one used.</p>
          </>
        )}
      </div>
    </div>
  )
}

export default function Outline({ ctx, file: fileProp, line = 0, onVersions, className = 'min-h-[200px] flex-1' }) {
  const file = fileProp ?? ctx.file ?? ctx.place?.file ?? ''
  const api = useSourceApi(ctx)
  const [q, setQ] = useState('')
  const [sel, setSel] = useState(-1)
  const [picked, setPicked] = useState(null)
  const [compare, setCompare] = useState('')
  const box = useRef(null)
  const r = useLoad(api && file ? () => api.outline(file) : null, [api, file], { fresh: `${ctx.src} ${file}` })
  useEffect(() => { setQ(''); setSel(-1); setPicked(null) }, [ctx.src, file])
  const rows = useMemo(() => outlineRows(r.data, q), [r.data, q])
  const here = useMemo(() => (line ? funcAt(r.data?.funcs, line) : null), [r.data, line])
  const hereAt = here ? rows.findIndex((x) => x.func && x.line === here.line) : -1
  const at = sel >= 0 ? Math.min(sel, rows.length - 1) : Math.max(0, hereAt)
  useEffect(() => { setSel(-1) }, [here?.line])
  const go = (row) => { if (row.line) ctx.goto({ file, line: row.line, func: row.func?.spec }) }
  const key = (e) => {
    if (e.ctrlKey || e.metaKey || e.altKey || !rows.length) return
    const to = moveIn(e.key, at, rows.length)
    if (to >= 0) { e.preventDefault(); setSel(to) }
    else if (e.key === 'Enter') { e.preventDefault(); go(rows[at]) }
    else if ((e.key === 'ArrowRight' || e.key === ' ') && rows[at].func) { e.preventDefault(); setPicked(rows[at].func) }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); setPicked(null) }
  }
  const draw = (row, i) => {
    const [sign, tone, word] = SIGN[row.kind]
    return (
      <div key={`${row.kind}-${row.name}-${row.line}`} role="presentation" style={{ height: ROW, paddingLeft: 10 + row.depth * 14 }}
        className={`group/row flex items-center pr-2 ${i === hereAt ? 'bg-warning/15' : i === at ? 'bg-surface2' : 'hover:bg-surface2'}`}>
        <div id={`ol-${i}`} role="option" aria-selected={i === at} onClick={() => { setSel(i); go(row) }}
          title={row.elsewhere ? `${row.name} is declared in another file of this package` : row.func?.doc || `${word} ${row.name}, line ${row.line}`}
          className={`flex h-full min-w-0 flex-1 items-center gap-1.5 font-mono text-[11px] ${row.elsewhere ? 'cursor-default' : 'cursor-pointer'}`}>
          <span aria-hidden="true" className={`w-3 shrink-0 text-center font-semibold ${tone}`}>{sign}</span>
          <span className="sr-only">{word}</span>
          <span className={`truncate ${row.kind === 'type' ? 'font-semibold text-fg' : 'text-fg'}`}>{row.name}</span>
          {(row.elsewhere || row.of) && <span className="shrink-0 text-[10px] text-muted">{row.elsewhere ? 'in another file' : row.of}</span>}
          {i === hereAt && <span className="shrink-0 font-sans text-[10px] font-semibold text-warning">here</span>}
          {row.line > 0 && <span className="ml-auto shrink-0 pl-1 text-[10px] text-muted">{row.line}</span>}
        </div>
        {row.func && <button type="button" tabIndex={-1} aria-pressed={picked?.spec === row.func.spec} aria-label={`Calls of ${funcLabel(row.func)}`} title="Who calls it, and what it calls"
          onClick={() => setPicked(picked?.spec === row.func.spec ? null : row.func)} className={`ml-1 shrink-0 rounded p-0.5 hover:text-fg ${picked?.spec === row.func.spec ? 'text-primary' : 'text-muted'}`}><Icon.Both size={13} /></button>}
      </div>
    )
  }
  return (
    <Panel id="outline" title="Outline" className={className} bodyClass="flex min-h-0 flex-1 flex-col">
      {!file ? <p className="p-3 text-xs text-muted">Open a file to see its functions and types.</p>
        : r.error ? <Failed what="The outline could not be read:" error={r.error} onRetry={r.retry} />
          : !r.data ? <p className="p-3 text-xs text-muted">Reading {baseName(file)}…</p> : (
            <>
              <div className="shrink-0 border-b px-3 py-2">
                <input aria-label="Filter functions and types" className={`${inputCls} h-7 !py-0 !text-xs`} placeholder={`Functions and types of ${baseName(file)}`} value={q} onChange={(e) => { setQ(e.target.value); setSel(0) }}
                  onKeyDown={(e) => { if (e.key === 'ArrowDown') { e.preventDefault(); box.current?.focus() } else if (e.key === 'Enter' && rows.length) go(rows[at]); else if (e.key === 'Escape' && q) { e.stopPropagation(); setQ('') } }} />
              </div>
              {!rows.length && <p className="p-3 text-xs text-muted">{q ? 'Nothing here has that name.' : 'This file declares no functions or types.'}</p>}
              <LongList rows={rows} rowH={ROW} draw={draw} at={at} center={hereAt + 1} boxRef={box} className="py-1 outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40"
                box={{ role: 'listbox', 'aria-label': `Outline of ${baseName(file)}. Enter opens, right arrow shows the calls.`, tabIndex: 0, 'aria-activedescendant': rows.length ? `ol-${at}` : undefined, onKeyDown: key }} />
              {picked && <Calls ctx={ctx} func={picked} onClose={() => { setPicked(null); box.current?.focus() }} onVersions={onVersions || setCompare} />}
            </>
          )}
      {compare && <Versions ctx={ctx} func={compare} onClose={() => setCompare('')} />}
    </Panel>
  )
}
