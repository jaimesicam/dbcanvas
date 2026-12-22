import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../Icons.jsx'
import { Badge, Button, inputCls } from '../../ui.jsx'
import { DbxGrid } from '../../DbxGrid.jsx'
import { ExplainView } from '../../scratch/ExplainCard.jsx'
import { parseExplain } from '../../../lib/scratch/explain.js'
import { dbxApi, fmtDuration, fmtNumber } from '../../../lib/dbxApi.js'
import { WatchControls, useWatch } from '../measure/Watch.jsx'
import { sampleMembers, submissionFor } from './across.js'
import { alignRuns, errText, membersApi, mergeRuns, planGroups, setCount } from './lib.js'
import { autoMode } from '../ResultSet.jsx'
import { Choice, MemberGrid } from './MemberGrid.jsx'
import { ParamsForm } from '../ParamsForm.jsx'
import { missingParams } from '../../../lib/dbxParams.js'
import { RunningStrip } from '../RunningPanel.jsx'
import { SendEvidence } from '../Evidence.jsx'
import { KeepButton } from '../KeepButton.jsx'
import { runGrid, runPlans, watchedMembers } from '../../../lib/dbxKeep.js'

const text = (tab, engine) => (engine === 'valkey' || engine === 'mongodb' ? tab.command : tab.sql) || ''

// RunView: one statement on every ticked member. ask is what the editor's shortcut sent; it is
// run once, when the members are known.
export function RunView({ conn, cluster, members, tab, ask, onOpenValue }) {
  const engine = conn.engine
  const [stmt, setStmt] = useState(() => (ask && !ask.taken && ask.sql) || text(tab, engine))
  const [busy, setBusy] = useState('') // the running call's query id
  const [out, setOut] = useState(null) // { runs, plan } | { error }
  const [asking, setAsking] = useState(null) // { does, word, sql }
  const since = useRef(0) // when it was started
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])

  // The values of its :name parameters start as the tab's and stay on this page.
  const [vals, setVals] = useState({ params: tab.params || {}, paramTypes: tab.paramTypes || {}, askParams: null })
  const run = async (extra = {}, sql = stmt, given = {}) => {
    const { asWritten, params = vals.params } = given
    if (!asWritten && missingParams(sql, params, vals.paramTypes, engine).length) { setVals((v) => ({ ...v, askParams: { sql, override: { extra } } })); return }
    const queryId = `m-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const body = { ...submissionFor(conn, { ...tab, ...(asWritten ? { params: {}, paramTypes: {} } : { ...vals, params }) }, sql), queryId, members: members.map((m) => m.id), ...extra }
    since.current = Date.now()
    setBusy(queryId); setAsking(null)
    let next
    try {
      const r = await membersApi.run(body)
      if (r.confirm) { if (alive.current) { setAsking({ does: r.confirm, word: r.word, sql, given }); setBusy('') } return }
      next = { runs: r.members, plan: !!extra.explain, sharded: r.sharded, sql: body.sql || body.command || (body.mongo ? JSON.stringify(body.mongo) : ''), database: body.database }
    } catch (e) { next = { error: e.message } }
    if (alive.current) { setOut(next); setBusy('') }
  }
  useEffect(() => {
    if (!ask || ask.taken || !members.length) return
    ask.taken = true
    if (ask.sql) setStmt(ask.sql)
    run({}, ask.sql || stmt)
  }, [ask, members]) // eslint-disable-line react-hooks/exhaustive-deps

  const [watching, setWatching] = useState(false)
  const watched = useRef('')
  const w = useWatch({ sample: () => sampleMembers(conn, { ...tab, ...vals }, watched.current, members.map((m) => m.id)) })
  const nothing = !stmt.trim()
  const why = nothing ? 'Write a statement first.' : 'Tick at least one member.'
  const canPlan = engine === 'mysql' || engine === 'postgres' || engine === 'mongodb'
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="shrink-0 space-y-2 border-b px-3 py-2">
        <textarea aria-label="Statement for every member" value={stmt} onChange={(e) => setStmt(e.target.value)} spellCheck={false}
          onKeyDown={(e) => { if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && !busy && !nothing && members.length) { e.preventDefault(); run() } }}
          rows={Math.min(8, Math.max(2, stmt.split('\n').length))} placeholder={{ valkey: 'INFO replication', mongodb: 'db.orders.countDocuments({})' }[engine] || 'SELECT …'}
          className="ui-input w-full resize-y rounded-md border bg-bg p-2 font-mono text-xs outline-none focus:border-primary" />
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          {busy
            ? <Button size="sm" variant="danger" onClick={() => dbxApi.cancel(busy).catch(() => {})}><Icon.Pause size={12} /> Cancel</Button>
            : <Button size="sm" disabled={nothing || !members.length} why={why} onClick={() => run()}><Icon.Play size={12} /> Run on {members.length} {members.length === 1 ? 'member' : 'members'}</Button>}
          {canPlan && !busy && (
            <Button size="sm" variant="subtle" disabled={nothing || !members.length} why={why} onClick={() => run({ explain: true })}
              title="Ask every member how it would run this. The statement itself is not run.">Plan on each</Button>
          )}
          <button type="button" aria-expanded={watching} onClick={() => setWatching(!watching)} title="Run it every few seconds and see what changes, a line for each member"
            className={`rounded-md border px-2 py-1 text-xs hover:bg-surface2 ${watching ? 'border-primary bg-primary/10 text-primary' : ''}`}>Watch</button>
          <span className="min-w-0 flex-1">
            Each member gets a connection of its own{tab.runAs ? <>, as <code>{tab.runAs}</code></> : null}{tab.database ? <>, in <code>{tab.database}</code></> : null}, for reading. The tab's transaction and session settings do not apply.
          </span>
        </div>
      </div>
      <ParamsForm tab={{ ...vals, sql: stmt, command: stmt, connectionId: conn.id, result: out }} conn={conn} patch={(p) => setVals((v) => ({ ...v, ...p }))} onRun={({ extra, ...given }) => run(extra, stmt, given)} />
      {watching && (
        <div className="shrink-0 space-y-2 border-b px-3 py-2 text-xs">
          <WatchControls w={{ ...w, start: () => { watched.current = stmt; w.start() } }} disabled={nothing || !members.length} why={why} />
          {w.state && <KeepButton cell={() => watchedMembers({ conn, sql: watched.current, watch: w.kept(), database: tab.database })} />}
          <p className="text-muted">Each reading opens a connection to every member and closes it, which the servers count in their own figures.</p>
        </div>
      )}
      {asking && <AskWrite asking={asking} cluster={cluster} members={members} onCancel={() => setAsking(null)} onRun={(x) => run(x, asking.sql, asking.given)} />}
      {busy && <RunningStrip key={busy} since={since.current} what={out ? 'The answers below are from the run before.' : 'on every member ticked.'} />}
      <div className={`min-h-0 flex-1 overflow-hidden ${busy ? 'opacity-50' : ''}`}>
        {out && out.error && <p className="p-4 text-sm text-danger">{out.error}</p>}
        {out && out.runs && (out.plan ? <PlanOut runs={out.runs} keep={() => runPlans({ conn, runs: out.runs, sql: out.sql, database: out.database })} /> : <RunOut key={out.runs.map((r) => r.id).join()} runs={out.runs} engine={engine} sharded={out.sharded} onOpenValue={onOpenValue} keep={(pick) => runGrid({ conn, runs: out.runs, pick, sql: out.sql, database: out.database })} />)}
        {!out && !busy && !asking && <p className="p-6 text-center text-sm text-muted">The members' answers appear here side by side, with the cells that differ marked.</p>}
      </div>
    </div>
  )
}

// AskWrite: a statement that changes something runs on one named member, and only a server setting
// may go to all of them.
export function AskWrite({ asking, cluster, members, onCancel, onRun }) {
  const data = cluster.members.filter((m) => !m.error)
  const writers = data.filter((m) => m.writer)
  const [to, setTo] = useState(() => (writers[0] || {}).id || '')
  const setting = asking.does === 'setting'
  const chosen = data.find((m) => m.id === to)
  return (
    <div className="shrink-0 space-y-2 border-b border-warning/40 bg-warning/10 px-3 py-2 text-xs">
      <p>
        <b>{asking.word || 'This statement'}</b> {setting
          ? 'changes the server it runs on. Settings are not replicated, so it can be made on every member or on one.'
          : 'changes data or the schema, so it runs on one member and replication takes it to the others.'}
        {!setting && cluster.sharded && ' On a shard it changes that shard only.'}
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label="Member to write on" value={to} onChange={(e) => setTo(e.target.value)} className={`${inputCls} w-auto py-1 text-xs`}>
          <option value="">Pick a member…</option>
          {data.map((m) => <option key={m.id} value={m.id}>{m.label}{m.role ? ` (${m.role})` : ''}</option>)}
        </select>
        <Button size="sm" variant="danger" disabled={!to} why="Pick the member to write on." onClick={() => onRun({ writes: true, writer: to })}>
          Run on {chosen ? chosen.label : 'one member'}
        </Button>
        {setting && <Button size="sm" variant="outline" disabled={!members.length} why="Tick at least one member." onClick={() => onRun({ writes: true, each: true })}>Run on all {members.length} ticked</Button>}
        <Button size="sm" variant="subtle" onClick={onCancel}>Do not run</Button>
        {chosen && !chosen.writer && !setting && (
          <span className="text-danger">{chosen.role ? `${chosen.label} is a ${chosen.role}: a change made there can part it from the others.` : `Whether ${chosen.label} takes writes is not known.`}</span>
        )}
      </div>
    </div>
  )
}

const HOW = {
  key: (a) => `Rows matched by ${a.keys.join(', ')}.`,
  position: () => 'Rows matched by their position, because no column names a row once. Add an ORDER BY to make the order the same.',
  one: () => '',
}

export function RunOut({ runs, engine = '', sharded, onOpenValue, keep }) {
  const [mode, setMode] = useState(sharded ? 'merged' : 'side')
  const [pick, setPick] = useState(0)
  const [who, setWho] = useState(0)
  const n = setCount(runs)
  const side = useMemo(() => alignRuns(runs, pick), [runs, pick])
  const merged = useMemo(() => mergeRuns(runs, pick), [runs, pick])
  const failed = runs.filter((r) => r.result && r.result.error)
  const spread = Math.max(...runs.map((r) => r.atMs || 0))
  const members = runs.map((r) => ({ id: r.id, label: r.label, error: r.result && r.result.error }))
  const one = runs[who] || runs[0]
  const oneSet = one && (((one.result && one.result.sets) || []).filter((s) => s.columns && s.columns.length)[pick])
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b bg-surface2/40 px-3 py-1.5 text-xs text-muted">
        {n > 0 && <Choice label="How to show it" value={mode} onChange={setMode} options={[
          ['side', 'Side by side', 'A row per value, a column per member'],
          ['merged', 'Merged', 'One result, with the member as a column'],
          ['one', 'One by one', "Each member's own result"]]} />}
        {mode === 'one' && n > 0 && <Choice label="Member" value={who} onChange={setWho} options={runs.map((r, i) => [i, r.label])} />}
        {n > 1 && (
          <select aria-label="Result" value={pick} onChange={(e) => setPick(Number(e.target.value))} className={`${inputCls} w-auto py-0.5 text-xs`}>
            {Array.from({ length: n }, (_, i) => <option key={i} value={i}>Result {i + 1} of {n}</option>)}
          </select>
        )}
        <span className="flex-1" />
        <span>{runs.map((r) => `${r.label} ${fmtDuration(r.result && r.result.durationMs)}`).join(' · ')}</span>
        {runs.length > 1 && <span title="How far apart the members started the statement, so how far apart their answers can be.">started within {fmtDuration(spread)}</span>}
        {keep && <SendEvidence title="One statement on every member" cells={() => [keep(pick)]} />}
      </div>
      {failed.map((r) => <p key={r.id} className="shrink-0 border-b border-danger/30 bg-danger/5 px-3 py-1.5 font-mono text-xs text-danger">{r.label}: {errText(r.result.error)}</p>)}
      {!n ? (
        <ul className="space-y-1 p-3 text-xs">
          {runs.filter((r) => !(r.result && r.result.error)).map((r) => {
            const aff = ((r.result && r.result.sets) || []).reduce((a, s) => a + (s.affectedRows || 0), 0)
            return <li key={r.id}><b>{r.label}</b>: done{aff ? `, ${fmtNumber(aff)} rows affected` : ', with no rows to show'}.</li>
          })}
        </ul>
      ) : (
        <div className="min-h-0 flex-1">
          {mode === 'side' && side && (
            <MemberGrid members={members} rows={side.rows} first={side.how === 'key' ? side.keys.join(' · ') : 'Value'} all missing="null" onOpenValue={onOpenValue} keep={keep ? null : undefined}>
              <span>{HOW[side.how](side)}</span>
              {side.truncated && <Badge tone="warning">truncated</Badge>}
            </MemberGrid>
          )}
          {mode === 'merged' && (
            <div className="flex h-full min-h-0 flex-col">
              {merged.total !== null && <p className="shrink-0 border-b px-3 py-1 text-xs">Sum of the members: <b className="tabular-nums">{fmtNumber(merged.total)}</b>{sharded ? '' : ' (members that hold the same rows are counted once each)'}</p>}
              <div className="min-h-0 flex-1"><DbxGrid columns={merged.columns} rows={merged.rows} truncated={merged.truncated} name="members" engine={engine} keepMode="members" onOpenValue={onOpenValue} /></div>
            </div>
          )}
          {mode === 'one' && (oneSet
            ? <DbxGrid columns={oneSet.columns} rows={oneSet.rows || []} truncated={oneSet.truncated} name={one.label} engine={engine} keepMode="members" mode={autoMode(oneSet)} onOpenValue={onOpenValue} />
            : <p className="p-4 text-sm text-muted">{one.label} returned no rows.</p>)}
        </div>
      )}
    </div>
  )
}

export function PlanOut({ runs, keep }) {
  const groups = useMemo(() => planGroups(runs), [runs])
  const failed = runs.filter((r) => r.result && r.result.error)
  return (
    <div className="h-full space-y-3 overflow-auto p-3 text-xs">
      {keep && groups.length > 0 && <div className="float-right"><SendEvidence title="The plan on every member" cells={() => [keep()]} /></div>}
      {groups.length > 0 && (
        <p className="text-muted">
          {groups.length === 1 ? 'Every member that answered has the same plan.' : `The members have ${groups.length} different plans.`} Compared by the steps and their order: costs and row estimates come from each server's own statistics and are left out.
        </p>
      )}
      {failed.map((r) => <p key={r.id} className="font-mono text-danger">{r.label}: {errText(r.result.error)}</p>)}
      {groups.map((g) => {
        const plan = parseExplain(g.text)
        return (
          <section key={g.labels.join()} className="rounded-lg border">
            <h3 className="border-b bg-surface2/40 px-3 py-1.5 font-semibold">{g.labels.join(', ')}</h3>
            <div className="p-3">{plan.error ? <pre className="overflow-auto font-mono">{g.text}</pre> : <ExplainView res={plan} details={false} />}</div>
          </section>
        )
      })}
      {!groups.length && !failed.length && <p className="text-muted">No plan was returned.</p>}
    </div>
  )
}
