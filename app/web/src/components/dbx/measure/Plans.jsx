// PlanTools: above the last plan. Run and measure it, keep it, compare two, ask another server for
// its plan, try an index, and see what the optimizer knew.
import { useEffect, useState } from 'react'
import { Badge, Button, inputCls } from '../../ui.jsx'
import { dbxApi, fmtBytes, fmtDuration } from '../../../lib/dbxApi.js'
import { parseExplain, fmtN } from '../../../lib/scratch/explain.js'
import { useDialog } from '../../Dialog.jsx'
import { ageText, bareStatement, cachedPlan, call, comparePlans, measureApi, planMeasured, planOf, rejectedPlans, writeVerb } from './lib.js'
import { CostView } from './Cost.jsx'
import { SendEvidence } from '../Evidence.jsx'
import { Problem, Queries, n0 } from './parts.jsx'
import { planCell, planPair } from '../../../lib/dbxKeep.js'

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
  const [local, setLocal] = useState(false)
  const [ended, setEnded] = useState('')
  const [left, setLeft] = useState([])
  const [out, setOut] = useState(null)
  const [err, setErr] = useState('')
  const [dialog, ask] = useDialog()
  const my = conn.engine === 'mysql'
  // MySQL measures the SELECT that finds the rows, in place of a one-table UPDATE or DELETE.
  const verb = writeVerb(stmt, conn?.engine)
  const writes = !!verb && !(my && ['UPDATE', 'DELETE'].includes(verb))
  useEffect(() => {
    let live = true
    call(measureApi.indexSuggest, { tab, conn, patch, sql: stmt, quiet: true }).then((d) => {
      if (!live) return
      setInfo(d); setLeft(d.leftovers || [])
      const first = (d.ideas || [])[0]
      setTable(tableId(first || d.tables[0]))
      setCols(first ? first.columns.join(', ') : '')
    }).catch((e) => { if (live) { setInfo({ ideas: [], tables: [] }); setErr(e.message) } })
    return () => { live = false }
  }, [stmt]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!info) return <p className="text-muted">Reading the statement and its tables…</p>
  const t = info.tables.find((x) => tableId(x) === table)
  const go = async () => {
    setErr(''); setOut(null); setEnded('')
    const extra = { hold: true, local: my && local, table: t.table, tableSchema: t.schema, columns: cols.split(',').map((c) => c.trim()).filter(Boolean), measured: measured && !writes }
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
  const waits = out?.held && !ended && (my || (tab.session && tab.session.tx?.state !== 'none' && !tab.sessionEnded))
  const choose = async (fn, extra) => {
    setErr('')
    try {
      const d = await call(fn, { tab, conn, patch, sql: stmt, extra })
      setEnded(d.kept ? `Kept as ${d.kept}.${out?.notLogged ? ' It was left out of the binary log, so a server restored from it will not have this index.' : ''}` : 'Dropped.')
      if (say) say(d.kept ? 'The index stays.' : 'The index is gone.')
    } catch (e) {
      if (e.data?.tried) setOut((o) => ({ ...o, tried: e.data.tried }))
      setErr(e.message)
    }
  }
  const build = async () => {
    if (!await ask.confirm({ title: `Build this index on ${out.table}?`, body: 'It was only described so far, so this builds it, without blocking writes to the table. Standbys get it through the write-ahead log.', confirmLabel: 'Build it' })) return
    choose(measureApi.indexKeep, { build: true, table: t.table, tableSchema: t.schema, columns: cols.split(',').map((c) => c.trim()).filter(Boolean) })
  }
  const dropLeft = async (x) => {
    try {
      await call(measureApi.indexDrop, { tab, conn, patch, sql: stmt, extra: { table: x.table, tableSchema: x.schema, index: x.index } })
      setLeft((l) => l.filter((y) => y !== x))
    } catch (e) { setErr(e.message) }
  }
  const topo = info.topology || {}
  return (
    <div className="space-y-2">
      {dialog}
      {left.map((x) => (
        <p key={x.index} className="flex flex-wrap items-center gap-2 text-warning">An index from an earlier try is still on {x.table}: <code className="font-mono">{x.index}</code>
          <Button size="sm" variant="outline" disabled={tab.running} why="Something is running in this tab." onClick={() => dropLeft(x)}>Drop it</Button></p>
      ))}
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
          <label className={`flex items-center gap-1 text-muted ${writes ? 'opacity-60' : ''}`} title={writes ? 'This statement writes, so only its estimates are compared.' : verb ? 'MySQL measures the SELECT that finds the rows it would change' : 'Run the statement for both plans'}>
            <input type="checkbox" checked={measured && !writes} disabled={writes} onChange={(e) => setMeasured(e.target.checked)} /> run and measure both
          </label>
          {my && !topo.galera && (topo.logBin || topo.group > 1 || topo.replicas > 0) && (
            <label className="flex items-center gap-1 text-muted" title="Left out of the binary log, the index is built here alone. With replicas behind this server it can then not be kept.">
              <input type="checkbox" checked={local} onChange={(e) => setLocal(e.target.checked)} /> on this server only
            </label>
          )}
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
              {out.how === 'hypothetical' ? 'It was only described, not built.' : `Built in ${fmtDuration(out.buildMs)} here${out.held ? '' : ', and removed again'}.`}
              {out.indexBytes ? ` It takes ${out.how === 'hypothetical' ? 'about ' : ''}${fmtBytes(out.indexBytes)}.` : ''}
              {out.measured ? ` The statement took ${fmtDuration(out.beforeMs)} without it and ${fmtDuration(out.afterMs)} with it.` : ''}
            </span>
          </p>
          <CompareView a={{ label: 'Without the index', text: out.before }} b={{ label: 'With the index', text: out.after }} />
          <SendEvidence title={`An index on ${out.table || t.table}`} say={say} cells={() => [planPair({ conn, title: `An index on ${out.table || t.table} (${cols}) ${out.used ? 'was used' : 'was not used'}`, stmt, a: { label: 'Without the index', text: out.before }, b: { label: 'With the index', text: out.after } })]} />
          {out.standIn && <p className="text-muted">MySQL measures no plan for a one-table {verb}, so these are of the SELECT that finds its rows.</p>}
          <div className="flex flex-wrap items-center gap-2">
            {waits && <>
              <Button size="sm" onClick={() => choose(measureApi.indexKeep, { tried: out.tried })} disabled={tab.running} why="Something is running in this tab." title={my ? 'The index that was built is made visible. Nothing is built again.' : 'Commits the transaction the index was built in. Nothing is built again.'}>Keep it</Button>
              <Button size="sm" variant="outline" onClick={() => choose(measureApi.indexDrop, { tried: out.tried })} disabled={tab.running} why="Something is running in this tab.">Drop it</Button>
              <span className="text-muted">{my ? `${out.how === 'ignored' ? 'Ignored' : 'Invisible'} until you choose. It is dropped after 10 minutes.` : `Writes to ${out.table} wait until you choose, or for 2 minutes at most.`}</span>
            </>}
            {out.held && !waits && !ended && <span className="text-warning">Its transaction has ended, and the index with it.</span>}
            {ended && <b role="status">{ended}</b>}
            {out.how === 'hypothetical' && !ended && <Button size="sm" onClick={build} disabled={tab.running} why="Something is running in this tab.">Keep it: build it now</Button>}
            {!ended && <Button size="sm" variant="outline" title="The statement goes to the editor. Nothing is run."
              onClick={() => { patch({ sql: `${(tab.sql || '').replace(/[\s;]*$/, '')};\n\n${out.keep}\n` }); if (say) say('The CREATE INDEX is in the editor.') }}>Write the CREATE INDEX</Button>}
          </div>
        </>
      )}
      <Queries list={out?.queries} say={say} />
    </div>
  )
}

const distinctPG = (d) => (d < 0 ? `about ${fmtN(Math.round(-d * 100))}% of rows distinct` : `about ${n0(d)} distinct`)

const histText = (c) => (!c.histogram ? 'no histogram' : [
  c.buckets > 0 && `${c.histType ? `${c.histType.toLowerCase().replace(/_/g, ' ')} ` : ''}histogram of ${n0(c.buckets)} bucket${c.buckets === 1 ? '' : 's'}`,
  c.common > 0 && `${n0(c.common)} common value${c.common === 1 ? '' : 's'} listed`,
  c.sampledPct > 0 && c.sampledPct < 100 && `from ${fmtN(c.sampledPct)}% of the rows`, c.gathered && `gathered ${c.gathered} UTC`,
].filter(Boolean).join(', ') || 'has a histogram')

export function KnewView({ d }) {
  return (
    <div className="space-y-2">
      {(d.tables || []).map((t) => (
        <div key={tableId(t)} className="rounded border bg-surface p-2">
          <p><b className="font-mono text-fg">{t.schema ? `${t.schema}.` : ''}{t.table}</b>{' '}
            <span className="text-muted">{t.known ? `about ${n0(t.rows)} rows` : 'row count not known'}{t.gathered ? `, statistics from ${ageText(t.ageS) || t.gathered}` : ''}{t.changed ? `, ${n0(t.changed)} rows changed since` : ''}</span></p>
          {t.note && <p className="text-warning">{t.note}</p>}
          {(t.indexes || []).map((i) => {
            const n = (i.distinct || [])[(i.distinct || []).length - 1]
            const per = t.rows && n ? t.rows / Math.max(1, n) : 0
            return (
              <p key={i.name} className="text-muted"><span className="font-mono text-fg">{i.name}</span> ({i.columns.join(', ')}){i.unique ? ' unique' : ''}
                {n !== undefined && `: about ${i.distinct.map(n0).join(', then ')} distinct${per ? `, so a value finds about ${fmtN(Math.max(1, Math.round(per)))} row${per < 1.5 ? '' : 's'}, ${fmtN(Math.min(100, Math.round((per / t.rows) * 1e4) / 100))}% of the table` : ''}`}
                {i.chosen ? <Badge tone="success">used</Badge> : i.candidate && <Badge>could be used</Badge>}</p>
            )
          })}
          {(t.columns || []).map((c) => (
            <p key={c.name} className="text-muted"><span className="font-mono text-fg">{c.name}</span>: {c.distinct ? `${distinctPG(c.distinct)}, ${fmtN(c.nullPct)}% NULL, ` : ''}{histText(c)}</p>
          ))}
          {(t.extended || []).map((x) => <p key={x} className="break-words font-mono text-[11px] text-muted">{x}</p>)}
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
    return call(measureApi.knew, { tab, conn, patch, sql: stmt, quiet: !refresh, extra: { refresh } })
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
          title="Runs ANALYZE on these tables, and on the histograms they have, which reads a sample of each and can change the plans of other sessions"
          onClick={async () => { if (await read(true)) onRun({ explain: true, sql: stmt }) }}>Refresh statistics and plan again</Button>
      )}
      <Queries list={d?.queries} say={say} />
    </div>
  )
}

// Behind: what the server made of the statement, and what it weighed.
export function BehindView({ d, now }) {
  const block = (title, text) => text && <details open={title !== 'Optimizer trace'}><summary className="cursor-pointer text-muted hover:text-fg">{title}</summary><pre className="mt-1 max-h-72 overflow-auto whitespace-pre-wrap break-words rounded border bg-bg p-2 font-mono text-[11px]">{text}</pre></details>
  return (
    <div className="space-y-2">
      {block('The statement as the server rewrote it', d.rewritten)}
      {d.rewrittenNote && <p className="text-muted">{d.rewrittenNote}</p>}
      {block('The plan with every expression', d.verbose)}
      {block('Optimizer trace', d.trace)}
      {d.traceNote && <p className="text-muted">{d.traceNote}</p>}
      {(d.cache || []).map((e, i) => {
        const plan = cachedPlan(e)
        return (
          <div key={i} className="space-y-1 rounded border bg-surface p-2">
            <p><b className="text-fg">Plan cache entry</b> <Badge tone={e.isActive ? 'success' : undefined}>{e.isActive ? 'in use' : 'not in use yet'}</Badge>{' '}
              <span className="text-muted">key {e.planCacheKey}{e.works !== undefined ? `, ${typeof e.works === 'object' ? Object.values(e.works)[0] : e.works} works when it was made` : ''}{e.host ? `, on ${e.host}` : ''}</span></p>
            {plan && now && <CompareView a={{ label: 'The plan cached', text: plan }} b={{ label: 'The plan shown below', text: now }} />}
            <details><summary className="cursor-pointer text-muted hover:text-fg">The entry as MongoDB returns it</summary><pre className="mt-1 max-h-72 overflow-auto rounded border bg-bg p-2 font-mono text-[11px]">{JSON.stringify(e, null, 2)}</pre></details>
          </div>
        )
      })}
      {d.cacheNote && <p className="text-muted">{d.cacheNote}</p>}
    </div>
  )
}

function BehindPanel({ tab, conn, patch, stmt, text, say }) {
  const [d, setD] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    let live = true
    call(measureApi.behind, { tab, conn, patch, sql: stmt, quiet: true }).then((x) => { if (live) setD(x) }).catch((e) => { if (live) setErr(e.message) })
    return () => { live = false }
  }, [stmt]) // eslint-disable-line react-hooks/exhaustive-deps
  return <>{!d && !err && <p className="text-muted">Asking the server…</p>}<Problem>{err}</Problem>{d && <BehindView d={d} now={text} />}<Queries list={d?.queries} say={say} /></>
}

const HINTS = {
  index: 'Use this index', noindex: 'Not this index', settings: 'Optimizer settings', text: 'Write a hint',
}
const HINT_EG = { mysql: { settings: 'index_merge=off', text: 'JOIN_ORDER(orders, customers)' }, postgres: { settings: 'enable_seqscan = off', text: 'HashJoin(orders customers)' } }

export function HintPanel({ tab, conn, patch, stmt, say, initial = null }) {
  const [info, setInfo] = useState(initial)
  const [kind, setKind] = useState((initial?.kinds || ['index'])[0])
  const [table, setTable] = useState(0)
  const [index, setIndex] = useState('')
  const [text, setText] = useState('')
  const [measured, setMeasured] = useState(false)
  const [out, setOut] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    if (initial) return undefined
    let live = true
    call(measureApi.hint, { tab, conn, patch, sql: stmt, quiet: true }).then((d) => { if (live) { setInfo(d); setKind(d.kinds[0]) } }).catch((e) => { if (live) setErr(e.message) })
    return () => { live = false }
  }, [stmt]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!info) return err ? <Problem>{err}</Problem> : <p className="text-muted">Reading the statement and its tables…</p>
  const t = info.tables[table]
  const byIndex = kind === 'index' || kind === 'noindex'
  const whole = kind === 'noindex' && conn.engine !== 'mysql' // no index at all, not "not this one"
  const pick = index || (t?.indexes || [])[0] || ''
  const ready = byIndex ? !!t && (whole || !!pick) : !!text.trim()
  const go = async () => {
    setErr(''); setOut(null)
    try {
      setOut(await call(measureApi.hint, { tab, conn, patch, sql: stmt, extra: { measured, hint: { kind, table: t?.table || '', schema: t?.schema || '', index: byIndex ? pick : '', text } } }))
    } catch (e) { setErr(e.message) }
  }
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label="Kind of hint" value={kind} onChange={(e) => { setKind(e.target.value); setText('') }} className={picker}>
          {info.kinds.map((k) => <option key={k} value={k}>{k === 'noindex' && conn.engine !== 'mysql' ? 'No index' : HINTS[k]}</option>)}
        </select>
        {byIndex && info.tables.length > 1 && <select aria-label="Table" value={table} onChange={(e) => { setTable(Number(e.target.value)); setIndex('') }} className={picker}>{info.tables.map((x, i) => <option key={i} value={i}>{x.table}{x.alias ? ` ${x.alias}` : ''}</option>)}</select>}
        {byIndex && !whole && <select aria-label="Index" value={pick} onChange={(e) => setIndex(e.target.value)} className={picker}>{(t?.indexes || []).map((x) => <option key={x} value={x}>{x}</option>)}</select>}
        {!byIndex && <input aria-label="Hint" value={text} onChange={(e) => setText(e.target.value)} placeholder={HINT_EG[conn.engine]?.[kind]} className={`${inputCls} w-72 py-1 font-mono text-xs`} />}
        <label className="flex items-center gap-1 text-muted" title="Runs the statement twice. One that writes is refused, except where only its rows are looked for."><input type="checkbox" checked={measured} onChange={(e) => setMeasured(e.target.checked)} /> run and measure both</label>
        <Button size="sm" onClick={go} disabled={tab.running || !ready} why={tab.running ? 'Something is running in this tab.' : byIndex ? 'This table has no index to name.' : 'Write the hint first.'}>Compare</Button>
      </div>
      {info.note && <p className="text-muted">{info.note}</p>}
      <Problem>{err}</Problem>
      {out?.warning && <p className="text-warning">The server says: {out.warning}</p>}
      {out?.after && <>
        {out.standIn && <p className="text-muted">MySQL measures no plan for a one-table write, so these are of the SELECT that finds its rows.</p>}
        {out.measured && out.beforeMs > 0 && <p className="text-muted">It took {fmtDuration(out.beforeMs)} without the hint and {fmtDuration(out.afterMs)} with it.</p>}
        <CompareView a={{ label: 'As written', text: out.before }} b={{ label: 'With the hint', text: out.after }} />
        <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded border bg-bg p-2 font-mono text-[11px]">{out.hinted}</pre>
      </>}
      <Queries list={out?.queries} say={say} />
    </div>
  )
}

// Rejected: the plans MongoDB weighed, each beside the one it took.
export function RejectedView({ text }) {
  const list = rejectedPlans(text)
  const [at, setAt] = useState(0)
  if (!list.length) return <p className="text-muted">MongoDB rejected no plan: this shape has only one here.</p>
  return (
    <div className="space-y-2">
      {list.length > 1 && <div className="flex flex-wrap gap-1.5">{list.map((_, i) => <button key={i} type="button" aria-pressed={at === i} onClick={() => setAt(i)} className={`rounded-md border px-2 py-0.5 ${at === i ? 'border-primary text-primary' : ''}`}>Plan {i + 1}</button>)}</div>}
      <CompareView a={{ label: 'The plan it took', text }} b={{ label: `Rejected${list.length > 1 ? `, ${at + 1} of ${list.length}` : ''}`, text: list[Math.min(at, list.length - 1)] }} />
    </div>
  )
}

export function PlanTools({ tab, conn, patch, onRun, say }) {
  const [open, setOpen] = useState('')
  const [pair, setPair] = useState(['', 'now'])
  const [err, setErr] = useState('')
  const [others, setOthers] = useState(null)
  const [busy, setBusy] = useState('')
  const [there, setThere] = useState(false)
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
  const planOn = async (c, run) => {
    setErr(''); setBusy(c.id)
    try {
      // As the account this tab runs as: another one can have other plans, or none.
      const as = tab.runAs ? { runAs: tab.runAs } : {}
      const text1 = sql ? { sql: stmt } : { command: stmt }
      const req = { ...text1, ...as, connectionId: c.id, database: tab.database, schema: tab.schema, limit: 500 }
      let res
      if (run) {
        let d = await measureApi.measurePlan(req)
        if (d.ask) {
          if (!await ask.confirm({ title: `Run it on ${c.label}?`, body: d.ask, confirmLabel: 'Run and roll back', danger: true })) return
          d = await measureApi.measurePlan({ ...req, confirm: true })
        }
        res = d.error ? d : d.result
      } else res = await dbxApi.query({ ...req, explain: true })
      if (res.error) throw new Error(`${c.label}: ${res.error.display || res.error.message}`)
      const here = { id: `h${Date.now()}`, label: label(), text, stmt }
      const there = { id: `t${Date.now()}`, label: `${kept.length + 2}. ${c.label}${c.version ? ` (${c.version})` : ''}, ${run ? 'measured' : 'estimated'}`, text: planOf((res.sets || [])[0]), stmt }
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
            {tool('other', 'Plan it on…', 'The same statement on another server of this stack', openOthers)}
            {tool('hint', 'Hint', 'The plan with and without a hint')}
            {!sql && tool('rejected', `Rejected plans (${rejectedPlans(text).length})`, 'The plans MongoDB weighed and did not take')}
            {sql && tool('index', 'Try an index', 'The plan with an index that is made for the moment. You then keep it or drop it')}
            <SendEvidence title={`Plan on ${conn.label}`} say={say} cells={() => [planCell({ tab, conn })]} />
            {sql && tool('knew', 'What the optimizer knew', 'Row estimates, when statistics were gathered, how selective each index is')}
            {tool('behind', sql ? 'Rewritten statement and trace' : 'Plan cache', sql ? 'What the server made of the statement, and what it weighed' : 'What this server remembers for this shape')}
          </>
        )}
      </div>
      {!many && tab.explain.extra?.cost && <button type="button" aria-expanded={open === 'cost'} onClick={() => toggle('cost')} className="text-left hover:underline"><b className="text-fg">{tab.explain.extra.cost.headline}</b> <span className="text-muted">{open === 'cost' ? 'Hide the figures' : 'Show the figures'}</span></button>}
      <Problem>{err}</Problem>
      {!many && open === 'compare' && kept.length > 0 && (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            {[a, b].map((p, i) => (
              <select key={i} aria-label={i ? 'Second plan' : 'First plan'} value={p.id} onChange={(e) => setPair(i ? [a.id, e.target.value] : [e.target.value, b.id])} className={picker}>
                {all.map((x) => <option key={x.id} value={x.id}>{x.label}</option>)}
              </select>
            ))}
            <SendEvidence title="Two plans compared" say={say} cells={() => [planPair({ conn, a, b, stmt: a.stmt || stmt })]} />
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
          {(others || []).length > 0 && <label className="flex items-center gap-1 text-muted" title="Runs the statement there. A write is asked about first and rolled back."><input type="checkbox" checked={there} onChange={(e) => setThere(e.target.checked)} /> run and measure there</label>}
          {(others || []).map((c) => (
            <button key={c.id} type="button" disabled={!!busy} onClick={() => planOn(c, there)} className="rounded-md border px-2 py-1 hover:bg-surface2 disabled:opacity-50">
              {c.label}{c.version ? ` ${c.version}` : ''}{c.role ? ` (${c.role})` : ''}{busy === c.id ? '…' : ''}</button>
          ))}
        </div>
      )}
      {!many && open === 'index' && <IndexPanel key={stmt} tab={tab} conn={conn} patch={patch} stmt={stmt} say={say} />}
      {!many && open === 'hint' && <HintPanel key={stmt} tab={tab} conn={conn} patch={patch} stmt={stmt} say={say} />}
      {!many && open === 'rejected' && <RejectedView text={text} />}
      {!many && open === 'behind' && <BehindPanel key={stmt} tab={tab} conn={conn} patch={patch} stmt={stmt} text={text} say={say} />}
      {!many && open === 'cost' && <CostView res={tab.explain} />}
      {!many && open === 'knew' && <KnewPanel key={stmt} tab={tab} conn={conn} patch={patch} stmt={stmt} onRun={onRun} say={say} />}
    </div>
  )
}
