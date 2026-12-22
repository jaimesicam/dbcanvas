// Try it first: how many rows a write would touch, and the write run in a transaction with its
// rows before and after, waiting for Commit or Roll back.
import { useEffect, useState } from 'react'
import { Button } from '../../ui.jsx'
import { cellDisplay, cellText, fmtDuration } from '../../../lib/dbxApi.js'
import { useDialog } from '../../Dialog.jsx'
import { call, measureApi, submission, writeVerb } from './lib.js'
import { Panel, Problem, Queries, n0 } from './parts.jsx'

// TouchLine sits under the bar while the editor holds one write.
export function TouchLine({ tab, conn, patch, say }) {
  const verb = writeVerb(tab.sql)
  const [touch, setTouch] = useState(null)
  const [err, setErr] = useState('')
  const [dialog, ask] = useDialog()
  const readOnly = !!conn.readOnly && !tab.armed
  useEffect(() => {
    setTouch(null); setErr('')
    if (!verb) return undefined
    let live = true
    const timer = setTimeout(() => {
      measureApi.touch({ ...submission(tab, conn), sessionId: tab.session?.id })
        // Half-written SQL does not plan: that is not worth a word until it is run.
        .then((d) => { if (live && d.known) setTouch(d) }).catch(() => {})
    }, 700)
    return () => { live = false; clearTimeout(timer) }
  }, [tab.sql, tab.connectionId, tab.database, tab.session?.id]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!verb || tab.tried) return null

  const off = tab.sessionOff && tab.sessionOffFor === tab.connectionId ? tab.sessionOff : ''
  const open = tab.session && tab.session.tx && tab.session.tx.state !== 'none'
  const go = async () => {
    setErr('')
    const body = `It runs for real in a transaction on this tab's connection${touch ? ` and, by its plan, ${/^about/.test(touch.text) ? `changes ${touch.text}` : touch.text}` : ''}. The rows it changes stay locked until you commit or roll back, or for 2 minutes at most, when it is rolled back.`
    if (!await ask.confirm({ title: 'Try it in a transaction?', body, confirmLabel: 'Try it' })) return
    try {
      const d = await call(measureApi.tryIt, { tab, conn, patch })
      patch({ tried: { ...d.tried, queries: d.queries, sessionId: d.session?.id } })
    } catch (e) { setErr(e.message) }
  }
  const why = off || (readOnly ? 'This connection is read-only here.' : open ? 'A transaction is already open in this tab.' : 'Something is running in this tab.')
  return (
    <div className="order-last flex w-full basis-full flex-wrap items-center gap-2 text-xs text-muted">
      {dialog}
      {touch && <span>This {verb} <b className={touch.whole ? 'text-warning' : 'text-fg'}>{/^about/.test(touch.text) ? `touches ${touch.text}` : touch.text}</b>, by its plan.</span>}
      <Button size="sm" variant="outline" onClick={go} disabled={!!off || readOnly || open || tab.running} why={why} title="Run it in a transaction, see its rows before and after, then commit or roll back">Try it in a transaction</Button>
      {err && <Problem>{err}</Problem>}
      {err && say && <button type="button" className="underline" onClick={() => setErr('')}>Dismiss</button>}
    </div>
  )
}

export function TriedRows({ tried }) {
  const { columns = [], rows = [], keyColumns = [] } = tried
  if (!rows.length) return null
  const isKey = (c) => keyColumns.some((k) => k.toLowerCase() === c.toLowerCase())
  // Only the columns that say something: the key, and those that changed in some row.
  const whole = rows.some((r) => !r.before || !r.after)
  const moved = columns.map((_, i) => rows.some((r) => r.before && r.after && cellText(r.before[i]) !== cellText(r.after[i])))
  const show = columns.map((_, i) => i).filter((i) => isKey(columns[i]) || moved[i] || whole)
  const cell = (r, i) => {
    if (!r.before) return <span className="text-success">{cellDisplay(r.after[i])}</span>
    if (!r.after) return <span className="text-danger line-through">{cellDisplay(r.before[i])}</span>
    if (cellText(r.before[i]) === cellText(r.after[i])) return cellDisplay(r.after[i])
    return <><span className="text-danger line-through">{cellDisplay(r.before[i])}</span> <span className="text-success">{cellDisplay(r.after[i])}</span></>
  }
  return (
    <div className="max-h-64 overflow-auto rounded border bg-surface">
      <table className="w-full font-mono text-[11px]">
        <thead className="sticky top-0 bg-surface2 text-left text-muted">
          <tr><th className="px-2 py-1" />{show.map((i) => <th key={i} className="px-2 py-1 font-medium">{columns[i]}</th>)}</tr>
        </thead>
        <tbody>
          {rows.map((r, n) => (
            <tr key={n} className="border-t align-top">
              <td className="whitespace-nowrap px-2 py-0.5 font-sans text-muted">{!r.before ? 'new' : !r.after ? 'gone' : 'was, now'}</td>
              {show.map((i) => <td key={i} className="max-w-[320px] truncate px-2 py-0.5">{cell(r, i)}</td>)}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function holdingText(h) {
  if (!h) return ''
  if (h.unknown) return h.unknown
  const out = []
  if (h.rowsLocked !== undefined) out.push(`${n0(h.rowsLocked)} row${h.rowsLocked === 1 ? '' : 's'} locked`)
  if (h.tablesLocked !== undefined) out.push(`locks on ${n0(h.tablesLocked)} table${h.tablesLocked === 1 ? '' : 's and indexes'}`)
  if (h.waiting) out.push(`${n0(h.waiting)} session${h.waiting === 1 ? ' is' : 's are'} waiting for it`)
  return out.length ? `Holding ${out.join(', ')}.` : ''
}

export function TryPanel({ tab, conn, patch, onRun, say }) {
  const t = tab.tried
  const [holding, setHolding] = useState(null)
  const live = !!tab.session && tab.session.id === t.sessionId && tab.session.tx?.state !== 'none' && !tab.sessionEnded
  useEffect(() => {
    if (!live) return undefined
    let on = true
    const read = () => measureApi.holding(t.sessionId).then((h) => {
      if (!on) return
      setHolding(h)
      // The transaction can end without us: the idle limit, or COMMIT typed in the editor.
      if (h.ended) patch({ session: null, sessionEnded: h.ended })
      else if (h.session?.tx?.state === 'none') patch({ session: h.session })
    }).catch(() => {})
    read()
    const timer = setInterval(read, 2000)
    return () => { on = false; clearInterval(timer) }
  }, [live, t.sessionId]) // eslint-disable-line react-hooks/exhaustive-deps

  const end = async (sql) => {
    const res = await onRun({ sql })
    if (res && !res.error) { patch({ tried: null }); if (say) say(sql === 'COMMIT' ? 'Committed.' : 'Rolled back.') }
  }
  const left = holding?.session?.closesInMs
  return (
    <Panel title={live ? 'Tried, and not kept yet' : 'This try has ended'} onClose={live ? null : () => patch({ tried: null })}
      note={`${n0(t.affected)} row${t.affected === 1 ? '' : 's'} affected in ${fmtDuration(t.durationMs)}.`}>
      <code className="block truncate text-muted" title={t.statement}>{t.statement.replace(/\s+/g, ' ')}</code>
      <TriedRows tried={t} />
      {t.noSample && <p className="text-muted">{t.noSample}</p>}
      {(t.rows || []).length > 0 && t.affected > t.rows.length && <p className="text-muted">{t.rows.length} of the {n0(t.affected)} rows are shown. What triggers or foreign keys changed in other tables is not.</p>}
      {live ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" onClick={() => end('COMMIT')} disabled={tab.running} why="Something is running in this tab.">Commit</Button>
          <Button size="sm" variant="outline" onClick={() => end('ROLLBACK')} disabled={tab.running} why="Something is running in this tab.">Roll back</Button>
          <span className="text-muted" role="status">{holdingText(holding)}{left !== undefined ? ` Rolled back by itself in ${Math.ceil(left / 1000)} s.` : ''}</span>
        </div>
      ) : <p className="text-muted">Its transaction is no longer open{tab.sessionEnded ? `: ${tab.sessionEnded}` : ' in this tab'}.</p>}
      <Queries list={t.queries} say={say} />
    </Panel>
  )
}
