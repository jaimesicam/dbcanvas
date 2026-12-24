import { useState } from 'react'
import { plural } from '../../lib/opsShell.js'
import { CiteLink, Fold, Nothing, ObjLink, Panel, Row, linkCls, mono } from './bits.jsx'

// ConfigMaps: the files the operator wrote for the pods, with their text at its place in the archive.

export const size = (n) => (n < 1024 ? `${n} bytes` : `${Math.round(n / 1024)} kB`)

export function mapsShown(maps, find) {
  const q = find.trim().toLowerCase()
  if (!q) return maps
  return maps.filter((m) => m.obj.name.toLowerCase().includes(q) || m.parts.some((p) => p.name.toLowerCase().includes(q) || p.lines.some((l) => l.t.toLowerCase().includes(q))))
}

function Entry({ ctx, part, find }) {
  const q = find.trim().toLowerCase()
  return (
    <div className="mt-2">
      <div className="flex flex-wrap items-baseline gap-x-3 text-xs"><b className={`${mono} font-semibold`}>{part.name}</b><span className="text-muted">{size(part.bytes)}</span><CiteLink ctx={ctx} cite={{ file: part.file, line: part.line }} /></div>
      {part.lines.length > 0 && (
        <div tabIndex={0} role="group" aria-label={`Text of ${part.name}`} className={`${mono} mt-1 max-h-96 overflow-auto rounded-lg bg-surface2/60 py-2 pr-3 leading-[17px]`}>
          {part.lines.map((l, i) => (
            <div key={i} className="flex gap-3">
              <span aria-hidden="true" className="w-12 shrink-0 select-none text-right text-muted/70">{l.n || ''}</span>
              <span className={`whitespace-pre ${q && l.t.toLowerCase().includes(q) ? 'bg-warning/25' : ''}`}>{l.t || ' '}</span>
            </div>
          ))}
        </div>
      )}
      {part.more > 0 && <button type="button" className={`${linkCls} mt-1 text-xs`} onClick={() => ctx.openFile(part.file, part.line + part.lines.length)}>Open the file for the other {plural(part.more, 'line')}</button>}
    </div>
  )
}

export default function ConfigMaps({ ctx, one, find = '', open: start = false }) {
  const [all, setAll] = useState(false)
  const maps = mapsShown(one.maps, find)
  const used = maps.filter((m) => m.used.length || find)
  const shown = all ? maps : used
  return (
    <Panel title="ConfigMaps" sub="The files the operator wrote for the pods, as the capture has them." pad={false}>
      {maps.length === 0 && <Nothing>{find && one.maps.length ? `No ConfigMap has “${find}” in it.` : 'No ConfigMap of this cluster is in the capture.'}</Nothing>}
      {shown.map((m) => (
        <Row key={m.obj.name}>
          <Fold open={start || !!find} title={m.obj.name} note={`${m.parts.map((p) => p.name).slice(0, 3).join(', ')}${m.parts.length > 3 ? ` and ${m.parts.length - 3} more` : ''}`}>
            <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs">
              <ObjLink ctx={ctx} obj={m.obj}>Open the object</ObjLink>
              {m.used.length > 0 ? <span>Read by {m.used.map((u, i) => <span key={`${u.kind}/${u.name}`}>{i > 0 && ', '}<ObjLink ctx={ctx} obj={u} kind /></span>)}</span> : <span className="text-muted">No pod mounts it.</span>}
              {m.by && <span>Written from <span className={mono}>{m.by}</span></span>}
            </p>
            {m.parts.map((p) => <Entry key={p.name} ctx={ctx} part={p} find={find} />)}
          </Fold>
        </Row>
      ))}
      {!find && maps.length > used.length && <Row><button type="button" aria-expanded={all} className={`${linkCls} text-xs`} onClick={() => setAll((v) => !v)}>{all ? 'Hide those that no pod mounts' : `Show ${maps.length - used.length} more that no pod mounts`}</button></Row>}
    </Panel>
  )
}
