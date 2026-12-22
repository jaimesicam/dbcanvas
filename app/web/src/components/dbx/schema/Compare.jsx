// Compare: the schemas of two databases of one engine, on the same server or on two, with the
// statements that would make one like the other. They are shown to be read and copied; nothing here
// runs them.
import { useMemo, useState } from 'react'
import { Icon } from '../../Icons.jsx'
import { Badge, Button, EmptyState, inputCls } from '../../ui.jsx'
import { copyText, download } from '../../../lib/dbxApi.js'
import { diffLines } from '../../../lib/scratch/diff.js'
import { Where } from './Where.jsx'
import { errText, schemaApi } from './api.js'

export const COMPARABLE = ['mysql', 'postgres', 'mongodb']

const STATE = {
  left: { mark: 'Only on the left', tone: 'warning' },
  right: { mark: 'Only on the right', tone: 'warning' },
  differs: { mark: 'Differs', tone: 'primary' },
  renamed: { mark: 'Another name', tone: 'muted' },
  order: { mark: 'Another order', tone: 'muted' },
}

function Side({ label, conns, value, onChange, want }) {
  const conn = conns.find((c) => c.id === value.connectionId) || null
  const stacks = [...new Map(conns.map((c) => [c.stackId, c.stackName]))]
  return (
    <fieldset className="flex min-w-0 flex-wrap items-center gap-1.5">
      <legend className="float-left mr-1 text-xs font-semibold text-muted">{label}</legend>
      <select aria-label={`${label} connection`} value={value.connectionId} onChange={(e) => onChange({ connectionId: e.target.value, database: '', schema: '' })} className={`${inputCls} w-auto max-w-[260px] py-1 text-xs`}>
        <option value="">Connection…</option>
        {stacks.map(([id, name]) => <optgroup key={id} label={name}>{conns.filter((c) => c.stackId === id).map((c) => <option key={c.id} value={c.id}>{c.label}</option>)}</optgroup>)}
      </select>
      {conn && <Where key={conn.id} conn={conn} label={label} want={want} value={value} onChange={(w) => onChange({ ...value, ...w })} />}
    </fieldset>
  )
}

export function Compare({ conn, conns, where, say }) {
  const usable = conns.filter((c) => COMPARABLE.includes(c.engine))
  const first = conn && COMPARABLE.includes(conn.engine) ? { connectionId: conn.id, database: where.database || '', schema: where.schema || '' } : { connectionId: '', database: '', schema: '' }
  const [left, setLeft] = useState(first)
  const [right, setRight] = useState({ connectionId: '', database: '', schema: '' })
  const [state, setState] = useState({ busy: false, res: null, err: '' })
  const engine = (usable.find((c) => c.id === left.connectionId) || {}).engine
  const same = left.connectionId === right.connectionId && left.database === right.database && left.schema === right.schema
  const why = !left.database || !right.database ? 'Pick a connection and a database on both sides.' : same ? 'Both sides are the same database.' : ''
  const change = (set) => (v) => { set(v); setState((s) => ({ ...s, res: null, err: '' })) }

  const run = async () => {
    setState({ busy: true, res: null, err: '' })
    try {
      const d = await schemaApi.compare(left, right)
      if (d.error) setState({ busy: false, res: null, err: `The ${d.side} side could not be read: ${errText(d.error)}` })
      else setState({ busy: false, res: d, err: '' })
    } catch (e) { setState({ busy: false, res: null, err: e.message }) }
  }
  if (!usable.length) return <EmptyState icon={<Icon.Both size={18} />} title="Nothing to compare" text="MySQL, PostgreSQL and MongoDB databases can be compared. None is running." />
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b px-3 py-2">
        <Side label="Left" conns={usable} value={left} onChange={(v) => {
          change(setLeft)(v)
          const e = (usable.find((c) => c.id === v.connectionId) || {}).engine
          if (e !== engine) setRight({ connectionId: '', database: '', schema: '' })
        }} />
        <button type="button" aria-label="Swap the sides" title="Swap the sides" onClick={() => { setLeft(right); setRight(left); setState((s) => ({ ...s, res: null })) }} className="rounded-md border p-1.5 text-muted hover:bg-surface2"><Icon.Both size={13} /></button>
        <Side label="Right" conns={usable.filter((c) => !engine || c.engine === engine)} value={right} onChange={change(setRight)} want={left.database} />
        <Button size="sm" onClick={run} disabled={!!why || state.busy} why={why || 'Reading both sides.'}>{state.busy ? 'Comparing…' : 'Compare'}</Button>
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {state.err && <p className="m-3 rounded-md border border-danger/40 bg-danger/5 p-2 text-xs text-danger">{state.err}</p>}
        {state.busy && <p role="status" className="p-6 text-sm text-muted">Reading both schemas…</p>}
        {!state.busy && !state.err && !state.res && (
          <EmptyState icon={<Icon.Both size={18} />} title="Compare two schemas"
            text="Pick two databases: on one server, on two members, or in two stacks. You see the tables, columns, indexes, constraints, options and routines that differ, and the statements that would make one like the other. Rows are not compared." />
        )}
        {state.res && <CompareResult res={state.res} say={say} />}
      </div>
    </div>
  )
}

const sideName = (s) => `${s.connection} · ${s.database}${s.schema ? `.${s.schema}` : ''}`

// scriptText is a direction's statements as one text, with what each would lose said above it.
export const scriptText = (res, dir, engine) => {
  const [to, from] = dir === 'toRight' ? [res.right, res.left] : [res.left, res.right]
  const c = engine === 'mongodb' ? '//' : '--'
  return `${[
    `${c} Run on ${sideName(to)}, this makes its schema like ${sideName(from)}.`,
    `${c} Written by DBCanvas from a comparison. Read it before you run it.`,
    '',
    ...(res[dir] || []).flatMap((s) => [...(s.loses ? [`${c} This loses ${s.loses}.`] : []), s.sql, '']),
  ].join('\n').trimEnd()}\n`
}

export function CompareResult({ res, say = () => {} }) {
  const [view, setView] = useState('diffs')
  const [kind, setKind] = useState('')
  const kinds = [...new Set(res.diffs.map((d) => d.kind))]
  const same = Object.entries(res.same || {})
  const notes = (res.notes || [])
  if (!res.diffs.length) {
    return (
      <div className="p-3">
        <EmptyState icon={<Icon.Check size={18} />} title="No difference found" text={`Compared: ${same.map(([k, n]) => `${n} ${plural(k, n)}`).join(', ') || 'nothing, both are empty'}.`} />
        <Notes notes={notes} />
      </div>
    )
  }
  return (
    <div className="space-y-3 p-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <div className="inline-flex overflow-hidden rounded-md border" role="group" aria-label="What to show">
          {[['diffs', `Differences (${res.diffs.length})`], ['toRight', 'Statements for the right'], ['toLeft', 'Statements for the left']].map(([id, label], i) => (
            <button key={id} type="button" aria-pressed={view === id} onClick={() => setView(id)} className={`px-2.5 py-1 ${i ? 'border-l' : ''} ${view === id ? 'bg-surface2 font-medium' : 'text-muted hover:text-fg'}`}>{label}</button>
          ))}
        </div>
        {view === 'diffs' && kinds.length > 1 && (
          <select aria-label="Kind" value={kind} onChange={(e) => setKind(e.target.value)} className={`${inputCls} w-auto py-1 text-xs`}>
            <option value="">Every kind</option>
            {kinds.map((k) => <option key={k} value={k}>{plural(k, 2)} ({res.diffs.filter((d) => d.kind === k).length})</option>)}
          </select>
        )}
        {same.length > 0 && <span className="text-muted">The same on both: {same.map(([k, n]) => `${n} ${plural(k, n)}`).join(', ')}</span>}
      </div>
      {view === 'diffs' && (
        <>
          <div className="grid grid-cols-2 gap-2 text-muted">
            {[res.left, res.right].map((s, i) => <div key={i} className="min-w-0 truncate" title={s.version}><b className="text-fg">{sideName(s)}</b> <span>{s.version}</span></div>)}
          </div>
          <div className="space-y-1.5">
            {res.diffs.filter((d) => !kind || d.kind === kind).map((d) => <Diff key={`${d.kind}/${d.name}`} d={d} />)}
          </div>
        </>
      )}
      {view !== 'diffs' && <Script res={res} dir={view} say={say} />}
      <Notes notes={notes} />
    </div>
  )
}

const plural = (k, n) => (n === 1 ? k : k === 'foreign key' ? 'foreign keys' : k === 'matview' ? 'materialized views' : `${k}s`)

const Notes = ({ notes }) => (notes.length > 0 ? <ul className="mt-3 list-disc space-y-0.5 pl-4 text-xs text-muted">{notes.map((n) => <li key={n}>{n}</li>)}</ul> : null)

function Diff({ d }) {
  const [open, setOpen] = useState(d.state === 'differs')
  const s = STATE[d.state] || STATE.differs
  return (
    <div className="rounded-md border bg-surface">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2 px-2 py-1.5 text-left hover:bg-surface2/60">
        <span className={`text-muted transition-transform ${open ? '' : '-rotate-90'}`}><Icon.Chevron size={11} /></span>
        <span className="text-muted">{d.kind === 'matview' ? 'materialized view' : d.kind}</span>
        <span className="min-w-0 truncate font-medium">{d.name}</span>
        <Badge tone={s.tone}>{s.mark}</Badge>
        <span className="flex-1" />
        {(d.items || []).length > 0 && <span className="text-muted">{d.items.length} {d.items.length === 1 ? 'difference' : 'differences'}</span>}
      </button>
      {open && (
        <div className="border-t">
          {(d.items || []).map((i, k) => (
            <div key={k} className={k ? 'border-t' : ''}>
              <div className="flex items-center gap-1.5 bg-surface2/40 px-2 py-1 text-muted">
                {i.kind}{i.name && i.kind !== i.name ? <b className="font-medium text-fg">{i.name}</b> : null}
                <span>{(STATE[i.state] || STATE.differs).mark.toLowerCase()}</span>
              </div>
              <Pair left={i.left} right={i.right} words />
            </div>
          ))}
          {(d.left || d.right) && (d.left && d.right ? <Lines left={d.left} right={d.right} /> : <Pair left={d.left} right={d.right} />)}
        </div>
      )}
    </div>
  )
}

// split finds what one line has that the other does not: the text between their common start and
// their common end. Cut back to whole words, so varchar(80) against varchar(60) marks the number.
export function changedPart(a, b) {
  const x = a.match(/\w+|\W/g) || []; const y = b.match(/\w+|\W/g) || []
  let i = 0
  while (i < x.length && i < y.length && x[i] === y[i]) i += 1
  let e = 0
  while (e < x.length - i && e < y.length - i && x[x.length - 1 - e] === y[y.length - 1 - e]) e += 1
  const cut = (l) => [l.slice(0, i).join(''), l.slice(i, l.length - e).join(''), l.slice(l.length - e).join('')]
  return [cut(x), cut(y)]
}

function Pair({ left = '', right = '', words = false }) {
  const [l, r] = words && left && right ? changedPart(left, right) : [[left], [right]]
  const cell = (p, tone, side) => (
    <pre aria-label={side} className="min-w-0 overflow-auto whitespace-pre-wrap break-words p-2 font-mono text-[11px] leading-relaxed">
      {p[0] || p[1] || p[2] ? <>{p[0]}{p[1] && <mark className={`rounded-sm text-inherit ${tone}`}>{p[1]}</mark>}{p[2]}</> : <span className="font-sans text-muted">Not there</span>}
    </pre>
  )
  return <div className="grid grid-cols-2 divide-x">{cell(l, 'bg-danger/20', 'Left')}{cell(r, 'bg-success/20', 'Right')}</div>
}

// Lines is code that differs, with what it has only on one side marked.
function Lines({ left, right }) {
  const lines = useMemo(() => diffLines(left, right), [left, right])
  return (
    <pre className="max-h-96 overflow-auto p-2 font-mono text-[11px] leading-relaxed">
      {lines.map((l, i) => (
        <div key={i} className={l.op === '-' ? 'bg-danger/15' : l.op === '+' ? 'bg-success/15' : ''}>
          <span className="mr-2 inline-block w-10 select-none text-muted">{l.op === '-' ? 'left' : l.op === '+' ? 'right' : ''}</span>{l.text}
        </div>
      ))}
    </pre>
  )
}

function Script({ res, dir, say }) {
  const engine = res.left.engine
  const [to, from] = dir === 'toRight' ? [res.right, res.left] : [res.left, res.right]
  const list = res[dir] || []
  const text = scriptText(res, dir, engine)
  const loses = list.filter((s) => s.loses)
  return (
    <div>
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <span className="min-w-0 flex-1">Run on <b>{sideName(to)}</b>, these would make its schema like <b>{sideName(from)}</b>. DBCanvas does not run them.</span>
        <Button size="sm" variant="subtle" disabled={!list.length} why="There is no statement." onClick={async () => say(await copyText(text) ? 'Copied.' : 'The browser did not allow copying.')}><Icon.Copy size={12} /> Copy</Button>
        <Button size="sm" variant="subtle" disabled={!list.length} why="There is no statement." onClick={() => download(`${to.database}-changes.${engine === 'mongodb' ? 'js' : 'sql'}`, text)}>Save</Button>
      </div>
      {loses.length > 0 && (
        <p className="mb-2 rounded-md border border-warning/40 bg-warning/10 p-2">
          {loses.length} of {list.length} statements lose data: {loses.slice(0, 5).map((s) => `${s.object} (${s.loses})`).join('; ')}{loses.length > 5 ? '; and more' : ''}. A renamed table or column looks like one dropped and one added.
        </p>
      )}
      {!list.length && <p className="text-muted">No statement changes what differs: it is only names or the order of columns, or it is fixed when the database is created.</p>}
      <div className="overflow-hidden rounded-md border">
        {list.map((s, i) => (
          <div key={i} className={`${i ? 'border-t' : ''} ${s.loses ? 'bg-danger/5' : ''}`}>
            {s.loses && <div className="px-2 pt-1.5 text-[11px] font-medium text-danger">Loses {s.loses}</div>}
            <pre className="overflow-auto whitespace-pre-wrap break-words p-2 font-mono text-[11px] leading-relaxed">{s.sql}</pre>
          </div>
        ))}
      </div>
      {engine === 'mysql' && list.some((s) => s.sql.includes('DELIMITER')) && <p className="mt-1.5 text-muted">DELIMITER is a command of the mysql client. Run the text there, as the editor of the Explorer does not know it.</p>}
    </div>
  )
}
