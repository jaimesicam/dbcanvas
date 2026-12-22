// KeptResult: a result in a tab of its own. It stays as it was: what ran, on which server and when
// are said above it, and nothing in it reads or writes a database.
import { useMemo, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button } from '../ui.jsx'
import { DbxGrid } from '../DbxGrid.jsx'
import { DbxChart } from '../DbxChart.jsx'
import { copyText, fmtDuration, fmtNumber } from '../../lib/dbxApi.js'
import { DocumentsView } from './DocumentsView.jsx'
import { autoMode } from './ResultSet.jsx'
import { planOf } from './measure/lib.js'
import { parseExplain } from '../../lib/scratch/explain.js'
import { ExplainView } from '../scratch/ExplainCard.jsx'
import { whoText } from './members/lib.js'
import { Time } from '../../lib/time.js'

// canKeep: there is a result, or a plan, to keep.
export const canKeep = (tab, res) => (!!res && !res.error && (res.sets || []).length > 0) || (!!tab.explain && !tab.explain.error && (tab.explain.sets || []).length > 0)

// keepResult is a tab's result, and its last plan, as a tab of its own. It has no session, no
// arming and no staged edits: those stay where they were made.
export function keepResult(tab, conn, result) {
  const plan = tab.explain && !tab.explain.error ? tab.explain : null
  const res = result && !result.error && (result.sets || []).length ? result : { ...plan, sets: [] }
  const s = res.session || tab.session || {}
  return {
    title: `${tab.title} (kept)`, connectionId: tab.connectionId, runAs: tab.runAs || '', database: tab.database, schema: tab.schema, view: 'results',
    kept: {
      sets: res.sets, durationMs: res.durationMs, warnings: res.warnings || [], at: res.at || Date.now(),
      where: conn ? `${conn.stackName} · ${conn.label}` : '', engine: conn ? conn.engine : '', database: tab.database,
      server: s.server || '', who: (res.extra && res.extra.who) || null, inTx: !!(s.tx && s.tx.state !== 'none'),
      statement: (res.sets || []).map((x) => x.statement).filter(Boolean).join(';\n') || (plan && res.sets.length === 0 && tab.explainRan ? tab.explainRan.text : '') || (tab.object ? tab.object.ref.name : ''),
      ...(plan ? { plan: plan.sets, planOf: (tab.explainRan && tab.explainRan.text) || '' } : {}), user: s.user || '',
      rowsView: tab.vertical ? 'records' : tab.rowsView,
    },
  }
}

export function KeptResult({ tab, patch, openTab, onOpenValue, say }) {
  const k = tab.kept
  const [view, setView] = useState(k.sets.length || !k.plan ? 'rows' : 'plan')
  const [at, setAt] = useState(0)
  const sets = useMemo(() => k.sets.filter((s) => s.columns && s.columns.length), [k])
  const set = sets[Math.min(at, sets.length - 1)]
  const docs = sets.some((s) => (s.documents || []).length)
  const mode = tab.rowsView || k.rowsView || autoMode(set)
  const views = [['rows', 'Results'], ...(docs ? [['documents', 'Documents']] : []), ...(set ? [['chart', 'Chart']] : []), ...(k.plan ? [['plan', 'Plan']] : [])]
  const text = k.engine === 'mongodb' || k.engine === 'valkey' ? { command: k.statement } : { sql: k.statement }
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <div className="shrink-0 space-y-1.5 border-b bg-surface2/40 px-3 py-2 text-xs">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone="primary">Kept result</Badge>
          <span>Ran on <b>{k.where || 'a connection that is gone'}</b>{k.database ? `, database ${k.database}` : ''}{k.server ? `, server ${k.server}` : ''}{k.user ? ` as ${k.user}` : ''}, <Time at={k.at} seconds />{k.durationMs ? `, in ${fmtDuration(k.durationMs)}` : ''}.</span>
          {k.who && <span className="text-muted">{whoText(k.who)}{k.who.server ? `: ${k.who.server}` : ''}.</span>}
          {k.inTx && <span className="text-warning">Read inside a transaction that was open then.</span>}
          <span className="flex-1" />
          <Button size="sm" variant="subtle" disabled={!k.statement} why="The statement is not known." onClick={() => openTab({ connectionId: tab.connectionId, database: tab.database, schema: tab.schema, runAs: tab.runAs || '', title: tab.title.replace(/ \(kept\)$/, ''), ...text })} title="It is not run">Open its statement in a tab</Button>
        </div>
        {k.statement && (
          <div className="flex items-start gap-2">
            <pre className="max-h-24 min-w-0 flex-1 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-bg p-1.5 font-mono text-[11px]">{k.statement}</pre>
            <button type="button" aria-label="Copy the statement" title="Copy the statement" className="mt-1 text-muted hover:text-fg" onClick={async () => say(await copyText(k.statement) ? 'Copied.' : 'The browser did not allow copying.')}><Icon.Copy size={12} /></button>
          </div>
        )}
        {k.warnings.length > 0 && <p className="text-warning">{k.warnings.join('\n')}</p>}
        <p className="text-muted">It stays as it was read, until the tab is closed or the page is loaded again. Add it to a notebook to keep it for good.</p>
      </div>
      {(views.length > 1 || sets.length > 1) && (
        <div className="flex shrink-0 items-center gap-1 border-b px-2 py-1 text-xs">
          {views.map(([id, label]) => <button key={id} type="button" aria-pressed={view === id} onClick={() => setView(id)} className={`rounded px-2 py-1 ${view === id ? 'bg-surface2 font-medium' : 'text-muted hover:bg-surface2/60'}`}>{label}</button>)}
          {sets.length > 1 && view !== 'documents' && view !== 'plan' && <><span className="flex-1" />{sets.map((s, i) => <button key={i} type="button" aria-pressed={at === i} title={s.statement} onClick={() => setAt(i)} className={`rounded px-2 py-1 ${at === i ? 'bg-surface2 font-medium' : 'text-muted hover:bg-surface2/60'}`}>Result {i + 1}</button>)}</>}
        </div>
      )}
      <div className="min-h-0 flex-1">
        {!set && view !== 'plan' && <p className="p-4 text-sm text-muted">The statement returned no rows.</p>}
        {set && view === 'rows' && (
          <DbxGrid key={at} columns={set.columns} rows={set.rows || []} truncated={set.truncated} rowLimit={(set.rows || []).length} engine={k.engine} name={tab.title} mode={mode}
            onMode={(m) => patch({ rowsView: m })} onOpenValue={onOpenValue}
            howMany={set.more && set.more.total != null ? <span className="text-xs text-muted">of {fmtNumber(set.more.total)}</span> : null} />
        )}
        {set && view === 'documents' && <DocumentsView sets={sets} tab={{ docsAside: tab.docsAside }} conn={null} patch={patch} onOpenValue={onOpenValue} />}
        {view === 'plan' && <KeptPlans sets={k.plan} of={k.planOf} />}
        {set && view === 'chart' && <DbxChart columns={set.columns} rows={set.rows || []} name={tab.title} kept={tab.chart} onSpec={(chart) => patch({ chart })} />}
      </div>
    </div>
  )
}

function KeptPlans({ sets, of }) {
  const plans = useMemo(() => sets.map((s) => { const text = planOf(s); return { text, parsed: text ? parseExplain(text) : null } }), [sets])
  return (
    <div className="h-full space-y-3 overflow-auto p-3">
      {of && <p className="truncate font-mono text-[11px] text-muted" title={of}>{of}</p>}
      {plans.map((p, i) => (p.parsed && !p.parsed.error ? <ExplainView key={i} res={p.parsed} /> : <pre key={i} className="font-mono text-xs leading-relaxed">{p.text || 'No plan returned.'}</pre>))}
    </div>
  )
}
