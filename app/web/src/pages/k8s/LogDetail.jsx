import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime, useTimeZone } from '../../lib/time.js'
import { sendHandoff } from '../../lib/handoff.js'
import { k8sLogsApi } from '../../lib/k8sApi.js'
import { clockOf, spanText, plural, LEVEL_WORD, LEVEL_TEXT } from '../../lib/k8sLogs.js'
import { small, Spin, CopyText } from './LogBits.jsx'

const KIND_LINE = {
  change: 'A change the board recorded. The lines around it are what each part said at that moment.',
  event: 'A Kubernetes event.',
  log: 'One line, whole.',
}

// Code is the place in the operator's source that writes a line.
function Code({ src, row }) {
  const [got, setGot] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    let over = false
    setGot(null); setErr('')
    k8sLogsApi.code(src, row.src, row.text).then((r) => { if (!over) setGot(r || {}) }, (e) => { if (!over) setErr(e.message) })
    return () => { over = true }
  }, [src, row.id]) // eslint-disable-line react-hooks/exhaustive-deps
  if (err) return <p className="border-t px-3 py-2 text-xs text-warning">{err}</p>
  if (!got) return <p className="flex items-center gap-2 border-t px-3 py-2 text-xs text-muted"><Spin /> Looking through the operator's source</p>
  const sn = got.snippet
  const others = (got.matches || []).slice(sn ? 1 : 0, 6)
  return (
    <div className="border-t">
      {!got.found && <p className="px-3 py-2 text-xs text-muted">{got.note || 'No place in the source writes this message.'}</p>}
      {sn && (
        <>
          <p className="px-3 pb-1 pt-2 font-mono text-[11px] text-fg [overflow-wrap:anywhere]">{sn.file}:{sn.line}{got.version ? <span className="text-muted"> · {got.operator} {got.version}</span> : null}</p>
          <pre className="max-h-72 overflow-auto bg-bg py-1 font-mono text-[11px] leading-[17px]">
            {(sn.lines || []).map((l, i) => (
              <div key={i} className={`w-max min-w-full px-3 ${sn.from + i === sn.line ? 'bg-warning/20' : ''}`}><span className="mr-3 inline-block w-8 select-none text-right text-muted">{sn.from + i}</span>{l || ' '}</div>
            ))}
          </pre>
        </>
      )}
      {others.length > 0 && (
        <div className="px-3 py-1.5 text-[11px] text-muted">
          {sn && <p>It could also be:</p>}
          {others.map((x) => <p key={`${x.file}:${x.line}`} className="font-mono [overflow-wrap:anywhere]">{x.file}:{x.line}{x.func ? ` ${x.func}` : ''}</p>)}
        </div>
      )}
      {got.found && got.note && <p className="px-3 py-1.5 text-[11px] text-muted">{got.note}</p>}
      {got.link && (
        <div className="px-3 py-2">
          <button type="button" className={small} onClick={() => { if (got.stackId && got.frameId) sendHandoff('dbcanvas.debugTarget', JSON.stringify({ target: `${got.stackId}/${got.frameId}`, ...(sn ? { file: sn.file, line: sn.line } : {}) })); location.hash = got.link }}><Icon.Bug size={13} /> Open in the Operator debugger</button>
        </div>
      )}
    </div>
  )
}

// LogDetail is the picked row in full, and what can be done from it.
export default function LogDetail({ row, name, colour, src, canGo, onGo, onOnly, onSelect, onAround, onClose, code }) {
  useTimeZone()
  const [showCode, setShowCode] = useState(false)
  useEffect(() => { setShowCode(false) }, [row?.id])
  if (!row) return <p className="p-3 text-xs text-muted">Pick a line to see it whole, open the board at its moment or select its object.</p>
  const object = row.kind === 'log' ? row.name || '' : [row.objKind, row.name].filter(Boolean).join(' ')
  const fields = row.json?.fields || []
  const word = LEVEL_WORD[row.level]
  return (
    <div>
      <div className="flex items-start gap-2 border-b px-3 py-2">
        <span aria-hidden="true" className="mt-1 h-2.5 w-2.5 shrink-0 rounded-sm" style={{ background: colour }} />
        <div className="min-w-0 flex-1">
          <h3 className="text-sm font-semibold text-fg [overflow-wrap:anywhere]">{name}{row.approx ? '' : ` at ${clockOf(row.t)}`}</h3>
          <p className="text-[11px] text-muted" title={fmtDateTime(row.t)}>
            {row.approx ? `This line has no time of its own.${row.t ? ' It stands where the one before it does.' : ''}` : KIND_LINE[row.kind]}
            {row.kind === 'event' && row.count > 1 ? ` It came ${plural(row.count, 'time')}${row.first ? `, ${spanText(row.first, row.t)}` : ''}.` : ''}
            {row.op === 'gap' && row.until ? ` ${spanText(row.t, row.until)}.` : ''}
            {row.cut ? ' It is longer than 16 KB and was cut.' : ''}
          </p>
        </div>
        <button type="button" title="Close" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={13} /></button>
      </div>
      {row.read?.label && (
        <div className="border-b px-3 py-2 text-xs">
          <p className="font-semibold text-fg">{row.read.label}</p>
          {row.read.meaning && <p className="mt-0.5 text-muted">{row.read.meaning}</p>}
          <p className="mt-0.5 text-[11px] text-muted">As Log Summary reads it.</p>
        </div>
      )}
      <div className="max-h-72 overflow-auto px-3 py-2 font-mono text-[11px] leading-[18px]">
        <p className={`whitespace-pre-wrap [overflow-wrap:anywhere] ${LEVEL_TEXT[row.level] || 'text-fg'}`}>{word && <span className="mr-1.5 font-sans font-semibold">{word}</span>}{row.json?.message || (fields.length ? '' : row.text)}</p>
        {fields.length > 0 && (
          <dl className="mt-1.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3">
            {fields.map((f, i) => (
              <div key={i} className="contents"><dt className="text-muted">{f.k}</dt><dd className="whitespace-pre-wrap text-fg [overflow-wrap:anywhere]">{f.v}</dd></div>
            ))}
          </dl>
        )}
      </div>
      <div className="flex flex-wrap gap-1.5 border-t px-3 py-2">
        {canGo && !row.approx && <button type="button" className={small} onClick={() => onGo(row.t)}><Icon.Timeline size={13} /> Board at this moment</button>}
        {row.kind !== 'log' && <button type="button" className={small} onClick={() => onAround(row)}><Icon.Logs size={13} /> What its pods said</button>}
        <button type="button" className={small} onClick={() => onOnly(row.src)}>Only this source</button>
        {row.uid && onSelect && <button type="button" className={small} title={object} onClick={() => onSelect(row.uid)}><Icon.Pointer size={13} /> <span className="max-w-48 truncate">Select {object || 'its object'}</span></button>}
        {code && <button type="button" aria-expanded={showCode} className={small} onClick={() => setShowCode(!showCode)}><Icon.Code size={13} /> Code that writes it</button>}
        <CopyText text={row.text} title="Copy the line as it was written" label="Copy" />
      </div>
      {showCode && <Code src={src} row={row} />}
    </div>
  )
}
