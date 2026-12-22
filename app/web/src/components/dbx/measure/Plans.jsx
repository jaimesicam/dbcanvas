// PlanTools: above the last plan. Run and measure it, keep it, compare two, ask another server for
// its plan, try an index, and see what the optimizer knew.
import { useEffect, useState } from 'react'
import { Badge, Button, inputCls } from '../../ui.jsx'
import { dbxApi, fmtBytes, fmtDuration } from '../../../lib/dbxApi.js'
import { parseExplain, fmtN } from '../../../lib/scratch/explain.js'
import { useDialog } from '../../Dialog.jsx'
import { bareStatement, call, comparePlans, measureApi, planMeasured, planOf, writeVerb } from './lib.js'
import { Problem, Queries, n0 } from './parts.jsx'

const KEEP = 8
const picker = `${inputCls} w-auto max-w-[260px] py-1 text-xs`
const isMeasured = (text) => planMeasured(parseExplain(text))

function Step({ n, diff }) {
  if (!n) return <div className="px-2 py-1 text-muted">no such step</div>
  const mark = (k) => (diff.includes(k) || diff.includes('only here') ? 'text-warning font-medium' : '')
  const est = n.rowsEst !== null && <span className={mark('expected rows')}>expected {fmtN(n.rowsEst)}</span>
  const act = n.neverExecuted ? <span>never run</span> : n.rowsAct !== null && <span className={mark('rows found')}>found {fmtN(n.rowsAct)}{n.loops > 1 ? ` × ${fmtN(n.loops)}` : ''}</span>
  return (
    <div className="px-2 py-1" style={{ paddingLeft: 8 + Math.min(n.depth, 10) * 10 }}>
      <span className={mark('how') || 'text-fg'}>{n.type}</span>
      {n.relation && <span className="font-mono"> on {n.relation}</span>}
      {n.index && <span className={`font-mono ${mark('index') || 'text-success'}`}> using {n.index}</span>}
      <div className="flex flex-wrap gap-x-2 text-muted">{est}{act}{n.timeMs !== null && <span>{fmtN(n.timeMs)} ms</span>}{n.off && <Badge tone="warning">{fmtN(n.off.times)}× off</Badge>}</div>
    </div>
  )
}

// CompareView is two plans side by side: a and b are { label, text, ms }.
export function CompareView({ a, b }) {
  const c = comparePlans(a.text, b.text)
  if (c.error) return <Problem>{c.error}</Problem>
  const sum = (p) => p.summary.filter(([k]) => /cost|time/i.test(k)).map(([k, v]) => `${k.toLowerCase()} ${v}`).join(', ')
  return (
    <div className="overflow-auto rounded border bg-surface">
      <p className="border-b px-2 py-1 text-muted">{c.changed ? `${c.changed} step${c.changed === 1 ? ' differs' : 's differ'}, marked at the left.` : 'The two plans have the same steps.'}</p>
      <div className="grid min-w-[560px] grid-cols-[6px_1fr_1fr]">
        <span className="bg-surface2" />
        {[[a, c.A], [b, c.B]].map(([p, parsed], i) => (
          <div key={i} className="border-l bg-surface2 px-2 py-1"><b className="text-fg">{p.label}</b> <span className="text-muted">{sum(parsed)}</span></div>
        ))}
        {c.rows.map((r, i) => (
          <div key={i} className="contents">
            <span className={`border-t ${r.diff.length ? 'bg-warning' : ''}`} title={r.diff.length ? `Differs: ${r.diff.join(', ')}` : ''} />
            <div className={`border-l border-t ${r.diff.length ? 'bg-warning/5' : ''}`}><Step n={r.a} diff={r.diff} /></div>
            <div className={`border-l border-t ${r.diff.length ? 'bg-warning/5' : ''}`}><Step n={r.b} diff={r.diff} /></div>
          </div>
        ))}
      </div>
    </div>
  )
}

const tableId = (t) => `${t.schema || ''}.${t.table}`

export function IndexPanel({ tab, conn, patch, stmt, say }) {
  const [info, setInfo] = useState(null)
  const [table, setTable] = useState('')
  const [cols, setCols] = useState('')
  const [measured, setMeasured] = useState(false)
  const [out, setOut] = useState(null)
  const [err, setErr] = useState('')
  const [dialog, ask] = useDialog()
  const writes = !!writeVerb(stmt)
  useEffect(() => {
    let live = true
    call(measureApi.indexSuggest, { tab, conn, patch, sql: stmt, quiet: true }).then((d) => {
      if (!live) return
      setInfo(d)
      const first = (d.ideas || [])[0]
      setTable(tableId(first || d.tables[0]))
      setCols(first ? first.columns.join(', ') : '')
    }).catch((e) => { if (live) { setInfo({ ideas: [], tables: [] }); setErr(e.message) } })
    return () => { live = false }
  }, [stmt]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!info) return <p className="text-muted">Reading the statement and its tables…</p>
  const t = info.tables.find((x) => tableId(x) === table)
  const go = async () => {
    setErr(''); setOut(null)
    const extra = { table: t.table, tableSchema: t.schema, columns: cols.split(',').map((c) => c.trim()).filter(Boolean), measured: measured && !writes }
    try {
      const q = await call(measureApi.indexTry, { tab, conn, patch, sql: stmt, extra })
      if (!await ask.confirm({ title: `Try an index on ${t.table}?`, body: `${q.ask}${extra.measured ? ' The statement itself runs twice, without the index and with it.' : ''}`, confirmLabel: 'Try it' })) return
      const d = await call(measureApi.indexTry, { tab, conn, patch, sql: stmt, extra: { ...extra, confirm: true } })
      setOut(d)
    } catch (e) {
      setErr(e.message)
      if (e.data?.leftover) setOut({ leftover: e.data.leftover, leftoverWhy: e.data.leftoverWhy })
    }
  }
  return (
    <div className="space-y-2">
      {dialog}
      {info.ideas.length > 0
        ? (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-muted">From the statement:</span>
            {info.ideas.map((i) => (
              <button key={tableId(i) + i.columns} type="button" title={`${i.why[0].toUpperCase()}${i.why.slice(1)}`}
                onClick={() => { setTable(tableId(i)); setCols(i.columns.join(', ')) }}
                className="rounded-md border px-2 py-0.5 font-mono hover:bg-surface2">{i.table} ({i.columns.join(', ')})</button>
            ))}
          </div>
        )
        : info.tables.length > 0 && <p className="text-muted">The conditions of this statement suggest no index that is not there already. You can still name one.</p>}
      {info.tables.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label="Table" value={table} onChange={(e) => setTable(e.target.value)} className={picker}>
            {info.tables.map((x) => <option key={tableId(x)} value={tableId(x)}>{x.table}{x.rows != null ? ` (about ${n0(x.rows)} rows)` : ''}</option>)}
          </select>
          <input aria-label="Columns of the index" value={cols} onChange={(e) => setCols(e.target.value)} placeholder="status, placed DESC" title={t ? `Columns: ${t.columns.join(', ')}` : ''}
            className={`${inputCls} w-64 py-1 font-mono text-xs`} />
          <label className={`flex items-center gap-1 text-muted ${writes ? 'opacity-60' : ''}`} title={writes ? 'This statement writes, so only its estimates are compared.' : 'Run the statement for both plans'}>
            <input type="checkbox" checked={measured && !writes} disabled={writes} onChange={(e) => setMeasured(e.target.checked)} /> run and measure both
          </label>
          <Button size="sm" onClick={go} disabled={tab.running || !cols.trim() || !t} why={tab.running ? 'Something is running in this tab.' : 'Name the columns first.'}>Try this index</Button>
        </div>
      )}
      <Problem>{err}</Problem>
      {out?.leftover && (
        <p role="alert" className="text-danger">The index could not be removed again ({out.leftoverWhy}). Drop it with <code className="font-mono">{out.leftover}</code></p>
      )}
      {out?.after && (
        <>
          <p>
            <b className={out.used ? 'text-success' : 'text-warning'}>{out.used ? 'The optimizer used it.' : 'The optimizer did not use it.'}</b>{' '}
            <span className="text-muted">
              {out.how === 'hypothetical' ? 'It was only described, not built.' : `Built in ${fmtDuration(out.buildMs)} here, and removed again.`}
              {out.indexBytes ? ` It takes ${out.how === 'hypothetical' ? 'about ' : ''}${fmtBytes(out.indexBytes)}.` : ''}
              {out.measured ? ` The statement took ${fmtDuration(out.beforeMs)} without it and ${fmtDuration(out.afterMs)} with it.` : ''}
            </span>
          </p>
          <CompareView a={{ label: 'Without the index', text: out.before }} b={{ label: 'With the index', text: out.after }} />
          <Button size="sm" variant="outline" title="The statement goes to the editor. Nothing is run."
            onClick={() => { patch({ sql: `${(tab.sql || '').replace(/[\s;]*$/, '')};\n\n${out.keep}\n` }); if (say) say('The CREATE INDEX is in the editor.') }}>Keep it: write the CREATE INDEX</Button>
        </>
      )}
      <Queries list={out?.queries} say={say} />
    </div>
  )
}

const distinctPG = (d) => (d < 0 ? `about ${fmtN(Math.round(-d * 100))}% of rows distinct` : `about ${n0(d)} distinct`)

export function KnewView({ d }) {
  return (
    <div className="space-y-2">
      {(d.tables || []).map((t) => (
        <div key={tableId(t)} className="rounded border bg-surface p-2">
          <p><b className="font-mono text-fg">{t.schema ? `${t.schema}.` : ''}{t.table}</b>{' '}
            <span className="text-muted">{t.known ? `about ${n0(t.rows)} rows` : 'row count not known'}{t.gathered ? `, statistics from ${t.gathered}` : ''}{t.changed ? `, ${n0(t.changed)} rows changed since` : ''}</span></p>
          {t.note && <p className="text-warning">{t.note}</p>}
          {(t.indexes || []).map((i) => (
            <p key={i.name} className="text-muted"><span className="font-mono text-fg">{i.name}</span> ({i.columns.join(', ')}){i.unique ? ' unique' : ''}
              {(i.distinct || []).length > 0 && `: about ${i.distinct.map(n0).join(', then ')} distinct${t.rows && i.distinct.length ? `, ${fmtN(t.rows / Math.max(1, i.distinct[i.distinct.length - 1]))} rows per value` : ''}`}</p>
          ))}
          {(t.columns || []).map((c) => (
            <p key={c.name} className="text-muted"><span className="font-mono text-fg">{c.name}</span>: {c.distinct ? `${distinctPG(c.distinct)}, ${fmtN(c.nullPct)}% NULL, ` : ''}{c.histogram ? 'has a histogram or common values' : 'no histogram'}</p>
          ))}
        </div>
      ))}
      {d.traceNote && <p className="text-muted">{d.traceNote}</p>}
      {d.trace && <details><summary className="cursor-pointer text-muted hover:text-fg">Optimizer trace</summary><pre className="mt-1 max-h-72 overflow-auto rounded border bg-bg p-2 font-mono text-[11px]">{d.trace}</pre></details>}
    </div>
  )
}

function KnewPanel({ tab, conn, patch, stmt, onRun, say }) {
  const [d, setD] = useState(null)
  const [err, setErr] = useState('')
  const read = (refresh) => {
    setErr('')
    return call(measureApi.knew, { tab, conn, patch, sql: stmt, quiet: !refresh, extra: { refresh, trace: conn.engine === 'mysql' } })
      .then((x) => { setD(x); return true }).catch((e) => { setErr(e.message); return false })
  }
  useEffect(() => { read(false) }, [stmt]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <div className="space-y-2">
      <Problem>{err}</Problem>
      {!d && !err && <p className="text-muted">Reading the statistics…</p>}
      {d && <KnewView d={d} />}
      {d && (
        <Button size="sm" variant="outline" disabled={tab.running || (conn.readOnly && !tab.armed)} why={tab.running ? 'Something is running in this tab.' : 'This connection is read-only here.'}
          title="Runs ANALYZE on these tables, which reads a sample of each and can change the plans of other sessions"
          onClick={async () => { if (await read(true)) onRun({ explain: true, sql: stmt }) }}>Refresh statistics and plan again</Button>
      )}
      <Queries list={d?.queries} say={say} />
    </div>
  )
}

export function PlanTools({ tab, conn, patch, onRun, say }) {
  const [open, setOpen] = useState('')
  const [pair, setPair] = useState(['', 'now'])
  const [err, setErr] = useState('')
  const [others, setOthers] = useState(null)
  const [busy, setBusy] = useState('')
  const [dialog, ask] = useDialog()
  const sets = tab.explain?.sets || []
  if (!conn || !sets.length || !['mysql', 'postgres', 'mongodb'].includes(conn.engine)) return null
  const sql = conn.engine !== 'mongodb'
  const set = sets[0]
  const stmt = bareStatement(set.statement)
  const many = sets.length > 1
  const text = planOf(set)
  const kept = tab.plans || []
  const measured = isMeasured(text)
  const now = { id: 'now', label: `${measured ? 'Measured' : 'Estimated'} plan shown below`, text }
  const label = () => `${kept.length + 1}. ${conn.label}, ${measured ? 'measured' : 'estimated'}, ${new Date().toLocaleTimeString()}`
  const keep = (p) => [...kept.filter((k) => k.text !== p.text || k.label !== p.label), { id: `p${Date.now()}${Math.random()}`, stmt, ...p }].slice(-KEEP)

  const measure = async () => {
    setErr('')
    try {
      const extra = {}
      let d = await call(measureApi.measurePlan, { tab, conn, patch, sql: stmt, extra })
      if (d.ask) {
        if (!await ask.confirm({ title: 'Run it to measure the plan?', body: d.ask, confirmLabel: 'Run and roll back', danger: true })) return
        d = await call(measureApi.measurePlan, { tab, conn, patch, sql: stmt, extra: { confirm: true } })
      }
      // The plan it replaces is kept, so the two can be compared.
      patch({ explain: d.result, plans: keep({ label: label(), text }), view: 'explain' })
    } catch (e) { setErr(e.message) }
  }
  const toggle = (id) => setOpen((o) => (o === id ? '' : id))
  const openOthers = async () => {
    toggle('other')
    if (others) return
    try {
      const d = await dbxApi.connections()
      const all = (d.stacks || []).flatMap((s) => (s.groups || []).flatMap((g) => g.connections || []))
      setOthers(all.filter((c) => c.engine === conn.engine && c.stackId === conn.stackId && c.id !== conn.id))
    } catch (e) { setOthers([]); setErr(e.message) }
  }
  const planOn = async (c) => {
    setErr(''); setBusy(c.id)
    try {
      const req = { sql: stmt, connectionId: c.id, database: tab.database, schema: tab.schema, limit: 500, explain: true }
      const res = await dbxApi.query(req)
      if (res.error) throw new Error(`${c.label}: ${res.error.display || res.error.message}`)
      const here = { id: `h${Date.now()}`, label: label(), text, stmt }
      const there = { id: `t${Date.now()}`, label: `${kept.length + 2}. ${c.label}${c.version ? ` (${c.version})` : ''}, estimated`, text: planOf((res.sets || [])[0]), stmt }
      patch({ plans: [...kept, here, there].slice(-KEEP) })
      setPair([here.id, there.id]); setOpen('compare')
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  const all = [...kept, now]
  const a = all.find((p) => p.id === pair[0]) || kept[kept.length - 1]
  const b = all.find((p) => p.id === pair[1]) || now
  const tool = (id, name, title, on) => (
    <button type="button" aria-expanded={open === id} title={title} onClick={on || (() => toggle(id))}
      className={`rounded-md border px-2 py-1 hover:bg-surface2 ${open === id ? 'border-primary bg-primary/10 text-primary' : ''}`}>{name}</button>
  )
  const rewritten = (tab.explain.warnings || []).filter((w) => /^Note 1003/.test(w)).map((w) => w.replace(/^Note 1003:\s*/, ''))
  return (
    <div className="shrink-0 space-y-2 border-b bg-surface2/30 px-3 py-2 text-xs">
      {dialog}
      <div className="flex flex-wrap items-center gap-2">
        {many ? <span className="text-muted">Several plans are shown. Explain one statement to measure it, compare it or try an index.</span> : (
          <>
            <Button size="sm" onClick={measure} disabled={tab.running} why="Something is running in this tab."
              title="Runs the statement, and shows the rows and the time of each step. A write is asked about first and rolled back.">{measured ? 'Measure again' : 'Run and measure'}</Button>
            <button type="button" className="rounded-md border px-2 py-1 hover:bg-surface2" onClick={() => { patch({ plans: keep({ label: label(), text }) }); if (say) say('Kept.') }}>Keep this plan</button>
            {kept.length > 0 && tool('compare', `Compare (${kept.length} kept)`, 'Two plans side by side, with the steps that differ marked')}
            {sql && tool('other', 'Plan it on…', 'The same statement on another server of this stack', openOthers)}
            {sql && tool('index', 'Try an index', 'The plan with an index that is made for the moment and removed again')}
            {sql && tool('knew', 'What the optimizer knew', 'Row estimates, when statistics were gathered, how selective each index is')}
          </>
        )}
      </div>
      <Problem>{err}</Problem>
      {!many && open === 'compare' && kept.length > 0 && (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            {[a, b].map((p, i) => (
              <select key={i} aria-label={i ? 'Second plan' : 'First plan'} value={p.id} onChange={(e) => setPair(i ? [a.id, e.target.value] : [e.target.value, b.id])} className={picker}>
                {all.map((x) => <option key={x.id} value={x.id}>{x.label}</option>)}
              </select>
            ))}
            <button type="button" className="text-muted underline" onClick={() => { patch({ plans: [] }); setOpen('') }}>Forget the kept plans</button>
          </div>
          {a.stmt !== undefined && (b.stmt ?? stmt) !== a.stmt && <p className="text-warning">These are plans of different statements.</p>}
          <CompareView a={a} b={b} />
        </div>
      )}
      {!many && open === 'other' && (
        <div className="flex flex-wrap items-center gap-2">
          {!others && <span className="text-muted">Reading the connections…</span>}
          {others && !others.length && <span className="text-muted">This stack has no other server of this kind.</span>}
          {(others || []).map((c) => (
            <button key={c.id} type="button" disabled={!!busy} onClick={() => planOn(c)} className="rounded-md border px-2 py-1 hover:bg-surface2 disabled:opacity-50">
              {c.label}{c.version ? ` ${c.version}` : ''}{c.role ? ` (${c.role})` : ''}{busy === c.id ? '…' : ''}</button>
          ))}
        </div>
      )}
      {!many && open === 'index' && <IndexPanel key={stmt} tab={tab} conn={conn} patch={patch} stmt={stmt} say={say} />}
      {!many && open === 'knew' && <KnewPanel key={stmt} tab={tab} conn={conn} patch={patch} stmt={stmt} onRun={onRun} say={say} />}
      {rewritten.length > 0 && <details className="text-muted"><summary className="cursor-pointer hover:text-fg">As the server rewrote it</summary><pre className="mt-1 whitespace-pre-wrap break-words rounded border bg-bg p-2 font-mono text-[11px]">{rewritten.join('\n')}</pre></details>}
    </div>
  )
}
