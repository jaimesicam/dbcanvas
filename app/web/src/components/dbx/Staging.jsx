// Staging: changes to rows, documents and keys, collected in the tab and applied together. The bar
// that counts them, the review of what they become, and the forms that add one where typing in a
// cell will not do: a whole document, a new element of a key, a key's expiry.
import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, inputCls } from '../ui.jsx'
import { Menu } from '../DbxGrid.jsx'
import { isBinary, isNull, request } from '../../lib/dbxApi.js'
import { clientText, identityKey, rowIdentity, stageCell, stageCounts, stageDelete, stageInsert, tableName } from '../../lib/dbxText.js'
import { KEY_EDIT, REMOVED, editKind, keyType, mongoChange, valkeyChange } from '../../lib/dbxEdit.js'
import { readCall } from '../../lib/dbxMongoShape.js'
import { Box, Problem, errText } from './ResultParts.jsx'

export const stageApi = {
  stage: (req) => request('POST', '/api/dbexplorer/stage', req),
  document: (req) => request('POST', '/api/dbexplorer/document', req),
}

const SQL = ['mysql', 'postgres']
export const textOf = (v, col, engine) => (isNull(v) ? null : clientText(v, col, engine))

// computed are the columns a server fills in itself and refuses in an INSERT.
export const computed = (detail, engine) => ((detail && detail.columns) || [])
  .filter((c) => (engine === 'mysql' ? /\b(STORED|VIRTUAL|PERSISTENT)\s+GENERATED\b/i.test(c.extra || '') : c.extra === 'generated' && c.default))
  .map((c) => c.name)

// docsOf says whether a set holds documents of one collection as they are stored: what a find
// returns. An aggregate's are its own.
export function docsOf(set, engine) {
  const c = engine === 'mongodb' && set && (set.documents || []).length ? readCall(set.statement) : null
  // One in another database is not edited here: a change goes to the tab's.
  return c && c.op === 'find' && !/getSiblingDB/.test(c.head) ? c.coll : ''
}
const garbled = (v) => typeof v === 'string' && v.includes('\ufffd') // bytes that are not text: writing them back would change them

// keyIdentity names one element of a key by the columns that do.
export function keyIdentity(type, columns, row) {
  const spec = KEY_EDIT[type]
  if (!spec || !row) return null
  if (!spec.id.length) return { value: 'the value' }
  const out = {}
  for (const n of spec.id) {
    const i = columns.findIndex((c) => c.name === n)
    if (i < 0 || garbled(row[i])) return null
    out[n] = String(row[i])
  }
  return out
}

// useStaging is what a result needs to be edited: the changes so far, and how a cell or a row of
// this engine becomes one. `stage` is null where nothing can be changed.
export function useStaging({ tab, conn, set, detail, ofTable, patch }) {
  const engine = conn ? conn.engine : ''
  const ref = tab.object ? tab.object.ref : null
  const caps = (conn && conn.capabilities) || {}
  const writable = !!conn && (caps.editableRows || (conn.unlockable && tab.armed))
  const coll = writable ? docsOf(set, engine) : ''
  // A key is read whole by opening it; what the console returned names no key.
  const type = engine === 'valkey' && ref && detail && detail.editable && set && !set.statement ? keyType(detail) : ''
  const kind = SQL.includes(engine) ? (ofTable && detail && detail.editable ? 'sql' : '') : coll ? 'mongo' : KEY_EDIT[type] ? 'key' : ''
  const refTo = kind === 'mongo' ? { database: tab.database || (ref && ref.database) || '', schema: '', name: coll, kind: 'collection' } : ref
  const owner = kind === 'sql' ? tableName(engine, ref) : kind ? `${engine}:${refTo.database}:${refTo.name}` : ''
  const staged = kind && tab.staged && tab.staged.table === owner ? tab.staged.list : []
  const setStaged = (list) => patch({ staged: list.length ? { table: owner, list } : null })

  const stage = useMemo(() => {
    if (!kind) return null
    const byKey = new Map(staged.map((x) => [x.key, x]))
    const made = new Set(computed(detail, engine))
    const infos = new Map(((detail && detail.columns) || []).map((c) => [c.name, c]))
    const docOf = kind === 'mongo' ? new Map(set.rows.map((r, i) => [r, (set.documents || [])[i]])) : null
    const idOf = {
      sql: (row) => rowIdentity(detail, set.columns, row, engine),
      mongo: (row) => { const d = docOf.get(row); return d && d._id !== undefined ? { _id: d._id } : null },
      key: (row) => keyIdentity(type, set.columns, row),
    }[kind]
    const keyOf = (row) => identityKey(idOf(row))
    const change = (row) => (staged.length ? byKey.get(keyOf(row)) : null) || null
    const name = (i) => set.columns[i].name
    const kindOf = (i, row) => (kind === 'sql' ? editKind((infos.get(name(i)) || {}).type || set.columns[i].databaseType, engine, row && row[i]) : 'text')
    return {
      kind, key: keyOf, change, editKind: kindOf,
      type: (i) => (infos.get(name(i)) || {}).type || '',
      nullable: (i) => (kind === 'mongo' ? true : kind === 'sql' && !!infos.get(name(i))?.nullable),
      canEdit: (i, row) => {
        if (!keyOf(row)) return false
        if (kind === 'sql') return infos.has(name(i)) && !made.has(name(i))
        if (kind === 'mongo') return name(i) !== '_id' && !/^\$|\./.test(name(i)) && !(change(row) || {}).text
        return KEY_EDIT[type].edit.includes(name(i)) && !garbled(row[i])
      },
      edit: (row, i, value) => setStaged(stageCell(staged, idOf(row), name(i), value, isBinary(row[i]) ? row[i] : textOf(row[i], set.columns[i], engine))),
      // A string's one row is the key itself, and that is deleted from the Key menu.
      remove: kind === 'key' && type === 'string' ? null : (row) => setStaged(stageDelete(staged, idOf(row))),
      removeField: kind === 'mongo' ? (row, i) => setStaged(stageCell(staged, idOf(row), name(i), REMOVED, textOf(row[i], set.columns[i], engine))) : null,
      identity: idOf,
    }
  }, [kind, staged, detail, set, engine, type]) // eslint-disable-line react-hooks/exhaustive-deps

  return { kind, type, engine, stage, staged, setStaged, refTo, owner }
}

// wireChanges is the list as it is sent.
export function wireChanges(st) {
  return st.staged.map((x) => (st.kind === 'mongo' ? mongoChange(x) : st.kind === 'key' ? valkeyChange(st.type, x) : { op: x.op, values: x.values, identity: x.identity }))
}

export function StagedBar({ st, tab, conn, patch, ensureSession, say, onWritten }) {
  const [review, setReview] = useState(false)
  const n = st.staged.length
  const what = { mongo: ['document', 'documents'], key: ['change', 'changes'] }[st.kind] || ['row', 'rows']
  return (
    <>
      {n > 0 && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-warning/40 bg-warning/10 px-3 py-1.5 text-xs">
          <span className="font-medium text-warning">{n} {n === 1 ? what[0] : what[1]} staged</span>
          <span className="text-muted">{stageCounts(st.staged)}. Nothing is written until you apply.</span>
          <div className="flex-1" />
          <Button size="sm" variant="subtle" onClick={() => st.setStaged([])}>Discard</Button>
          <Button size="sm" onClick={() => setReview(true)}>Review and apply</Button>
        </div>
      )}
      {review && (
        <ReviewDialog st={st} tab={tab} conn={conn} ensureSession={ensureSession} onClose={() => setReview(false)}
          onSession={(s) => patch({ session: s })}
          onApplied={(r) => {
            setReview(false)
            patch({ staged: null })
            const w = r.affectedRows === 1 ? what[0] : what[1]
            say(`${r.affectedRows} ${w} written${r.open ? `, in the transaction this tab has open. ${st.kind === 'key' ? 'Send EXEC' : 'Commit'} to keep them.` : st.kind === 'sql' ? ' and committed.' : '.'}`)
            onWritten()
          }}
          onKept={onWritten} />
      )}
    </>
  )
}

export function ReviewDialog({ st, tab, conn, ensureSession, onClose, onSession, onApplied, onKept = () => {}, initial = null }) {
  const [state, setState] = useState(initial || { busy: true })
  const [partly, setPartly] = useState('')
  const list = st.staged
  const send = async (preview) => {
    setState((s) => ({ ...s, busy: true, error: null }))
    try {
      const ses = await ensureSession()
      if (ses.error || !ses.session) {
        setState({ error: { message: ses.error ? errText(ses.error) : 'Changes are applied together on a connection the tab holds, and this route cannot hold one.' } })
        return
      }
      const r = await stageApi.stage({
        connectionId: tab.connectionId, runAs: tab.runAs || undefined, sessionId: ses.session.id, database: st.refTo.database, schema: st.refTo.schema, object: st.refTo.name, preview,
        allowWrites: !!(tab.armed && conn.unlockable), changes: wireChanges(st),
      })
      if (r.session) onSession(r.sessionEnded ? null : r.session)
      if (r.applied) { onApplied(r); return }
      if (r.kept > 0) { // some took effect: they are no longer to be applied
        setPartly(`${r.kept} of ${list.length} changes were written. Change ${r.failed} was not: ${errText(r.error)}`)
        const left = st.kind === 'mongo' ? list.slice(r.kept) : list.filter((_, i) => (r.left || [r.failed]).includes(i + 1))
        st.setStaged(left)
        onKept()
        return
      }
      setState((s) => ({ statements: r.statements && r.statements.length === list.length ? r.statements : s.statements, how: r.how || s.how, error: r.error, failed: r.failed, warnings: r.warnings, tried: !preview }))
    } catch (e) { setState((s) => ({ ...s, busy: false, error: { message: e.message } })) }
  }
  useEffect(() => { if (!initial && list.length) send(true) }, [list.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const open = tab.session && tab.session.tx && tab.session.tx.state === 'open'
  return (
    <Box wide title="Review the changes" onClose={onClose}
      sub={state.how || (st.kind !== 'sql' ? '' : open ? 'They go into the transaction this tab has open, and are kept when you commit it.' : 'All of them in one transaction, or none.')}
      footer={(
        <>
          <Button size="sm" variant="subtle" onClick={onClose}>{partly ? 'Close' : 'Not yet'}</Button>
          <Button size="sm" disabled={state.busy || !state.statements || !list.length} why={state.busy ? 'Reading the statements.' : list.length ? 'The changes could not be written as statements.' : 'Nothing is left to apply.'} onClick={() => { setPartly(''); send(false) }}>
            Apply {list.length} {list.length === 1 ? 'change' : 'changes'}
          </Button>
        </>
      )}>
      {partly && <Problem>{partly}</Problem>}
      {state.error && (
        <Problem>{state.tried ? 'Nothing was written. ' : ''}{errText(state.error)}{state.error.detail ? `\n${state.error.detail}` : ''}{state.error.hint ? `\n${state.error.hint}` : ''}</Problem>
      )}
      <ol className="mt-1 space-y-1">
        {list.map((x, i) => (
          <li key={x.key} className={`flex items-start gap-2 rounded-md border p-2 ${state.failed === i + 1 ? 'border-danger/60 bg-danger/5' : ''}`}>
            <span className="w-6 shrink-0 text-right tabular-nums text-muted">{i + 1}</span>
            <code className="min-w-0 flex-1 whitespace-pre-wrap break-words font-mono text-[11px]">{state.statements ? state.statements[i] : `${x.op}…`}</code>
            <button aria-label={`Drop change ${i + 1}`} title="Drop this change" className="shrink-0 text-muted hover:text-danger"
              onClick={() => { const l = list.filter((o) => o.key !== x.key); st.setStaged(l); if (!l.length) onClose() }}><Icon.Close size={12} /></button>
          </li>
        ))}
      </ol>
      {state.warnings && state.warnings.length > 0 && <p className="mt-3 text-warning">{state.warnings.join('\n')}</p>}
    </Box>
  )
}

// ------------------------------------------------------------------ a whole document

// DocDialog edits one document as mongosh writes it, or takes a new one. The text is checked by
// the server, which reads it, before it joins the staged changes.
export function DocDialog({ st, tab, conn, identity = null, ensureSession, onClose, initial = null }) {
  const [was, setWas] = useState(initial)
  const [text, setText] = useState(initial ?? (identity ? '' : '{\n  \n}'))
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const box = useRef(null)
  const key = identity ? identityKey(identity) : ''
  const before = identity && st.staged.find((x) => x.key === key)
  useEffect(() => {
    if (!identity || initial !== null) { if (box.current) box.current.focus(); return }
    if (before && before.text !== undefined) { setWas(before.wasText); setText(before.text); return }
    stageApi.document({ connectionId: tab.connectionId, runAs: tab.runAs || undefined, sessionId: (tab.session && tab.session.id) || undefined, database: st.refTo.database, collection: st.refTo.name, id: identity._id })
      .then((d) => { if (d.error) setErr(errText(d.error)); else { setWas(d.text); setText(d.text) } }).catch((e) => setErr(e.message))
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  const item = identity ? { key, op: 'update', identity, values: {}, was: {}, text, wasText: was } : { op: 'insert', text }
  const add = async () => {
    setBusy(true)
    setErr('')
    try {
      const ses = await ensureSession()
      if (ses.error) { setErr(errText(ses.error)); return }
      const r = await stageApi.stage({ connectionId: tab.connectionId, runAs: tab.runAs || undefined, sessionId: ses.session ? ses.session.id : '', database: st.refTo.database, object: st.refTo.name, preview: true, allowWrites: !!(tab.armed && conn.unlockable), changes: [mongoChange(item)] })
      if (r.error) {
        setErr(errText(r.error))
        if (r.error.position && box.current) { box.current.focus(); box.current.setSelectionRange(r.error.position - 1, r.error.position) }
        return
      }
      if (!identity) st.setStaged([...stageInsert(st.staged, {}).map((x) => (x.op === 'insert' && !x.text ? { ...x, text } : x))])
      else st.setStaged(before ? st.staged.map((x) => (x.key === key ? item : x)) : [...st.staged, item])
      onClose()
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const waiting = identity && was === null
  return (
    <Box wide title={identity ? 'Edit the document' : `New document in ${st.refTo.name}`} onClose={onClose}
      sub="As mongosh writes it, so that every type shows: 5 is an int, Double(5) a double, NumberLong(&quot;5&quot;) a long. Only the fields that you change are written."
      footer={<><Button size="sm" variant="subtle" onClick={onClose}>Cancel</Button><Button size="sm" disabled={busy || !!waiting || (!!identity && text === was)} why={waiting ? 'Reading the document.' : busy ? 'Checking it.' : 'Nothing has changed.'} onClick={add}>Stage {identity ? 'the changes' : 'the document'}</Button></>}>
      {before && before.text === undefined && before.op === 'update' && <p className="mb-2 text-warning">The fields changed in the grid are dropped when this is staged.</p>}
      {waiting && !err ? <p className="text-muted">Reading the document…</p> : (
        <textarea ref={box} aria-label="The document" rows={18} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false}
          className="ui-input w-full rounded-md border bg-bg p-2 font-mono text-xs leading-5 outline-none focus:border-primary" />
      )}
      {err && <Problem>{err}</Problem>}
    </Box>
  )
}

// ------------------------------------------------------------------ keys

const FIELD_LABEL = { field: 'Field', value: 'Value', member: 'Member', score: 'Score' }

export function KeyAddDialog({ st, onClose }) {
  const names = KEY_EDIT[st.type].add
  const [v, setV] = useState({})
  const bad = names.some((n) => (n === 'field' || n === 'member') && !(v[n] || '')) ? 'Fill it in first.' : names.includes('score') && !/^[+-]?(\d+(\.\d+)?(e[+-]?\d+)?|inf)$/i.test((v.score || '').trim()) ? 'The score is a number.' : ''
  return (
    <Box title={`Add to ${st.refTo.name}`} onClose={onClose} sub={{ list: 'It goes to the end of the list.', stream: 'The server gives the entry its id.', hash: 'A field that is already there gets this value.', zset: 'A member that is already there gets this score.' }[st.type]}
      footer={<><Button size="sm" variant="subtle" onClick={onClose}>Cancel</Button><Button size="sm" disabled={!!bad} why={bad} onClick={() => { st.setStaged(stageInsert(st.staged, Object.fromEntries(names.map((n) => [n, n === 'score' ? v[n].trim() : v[n] || ''])))); onClose() }}>Stage it</Button></>}>
      <div className="space-y-2">
        {names.map((n, i) => (
          <label key={n} className="block"><span className="mb-0.5 block text-muted">{FIELD_LABEL[n]}</span>
            {n === 'value' ? <textarea rows={3} autoFocus={i === 0} value={v[n] || ''} onChange={(e) => setV({ ...v, [n]: e.target.value })} spellCheck={false} className={`${inputCls} font-mono text-xs`} />
              : <input autoFocus={i === 0} value={v[n] || ''} onChange={(e) => setV({ ...v, [n]: e.target.value })} className={`${inputCls} py-1 font-mono text-xs`} />}</label>
        ))}
      </div>
    </Box>
  )
}

const put = (list, item) => [...list.filter((x) => x.key !== item.key), item]

export function ExpiryDialog({ st, ttl, onClose }) {
  const [n, setN] = useState('')
  const [unit, setUnit] = useState(60)
  const secs = Math.round(Number(n) * unit)
  const ok = n.trim() && Number.isFinite(secs) && secs > 0
  return (
    <Box title={`When ${st.refTo.name} expires`} sub={ttl ? `Now: ${ttl}` : ''} onClose={onClose}
      footer={(
        <>
          <Button size="sm" variant="subtle" onClick={onClose}>Cancel</Button>
          <Button size="sm" variant="subtle" onClick={() => { st.setStaged(put(st.staged, { key: 'ttl', op: 'ttl', ttl: -1 })); onClose() }}>Never</Button>
          <Button size="sm" disabled={!ok} why="Type a time first." onClick={() => { st.setStaged(put(st.staged, { key: 'ttl', op: 'ttl', ttl: secs })); onClose() }}>Stage it</Button>
        </>
      )}>
      <div className="flex items-center gap-2">
        <span>In</span><input aria-label="Time" autoFocus inputMode="decimal" value={n} onChange={(e) => setN(e.target.value)} className={`${inputCls} w-24 py-1 text-xs`} />
        <select aria-label="Unit" value={unit} onChange={(e) => setUnit(Number(e.target.value))} className={`${inputCls} w-auto py-1 text-xs`}>
          {[[1, 'seconds'], [60, 'minutes'], [3600, 'hours'], [86400, 'days']].map(([v, l]) => <option key={v} value={v}>{l}</option>)}
        </select>
        <span className="text-muted">from when it is applied</span>
      </div>
    </Box>
  )
}

export function KeyMenu({ st, detail }) {
  const [asking, setAsking] = useState(false)
  const ttl = ((detail.props || []).find((p) => p.label === 'TTL') || {}).value
  const item = 'block w-full rounded px-2 py-1 text-left text-xs hover:bg-surface2'
  return (
    <>
      <Menu label="Key" title="The expiry of the key, and the key itself">
        <button role="menuitem" className={item} onClick={() => setAsking(true)}>Expiry…</button>
        <button role="menuitem" className={`${item} text-danger`} onClick={() => st.setStaged([{ key: 'drop', op: 'drop' }])} title="Staged like any other change. Other staged changes of this key are dropped.">Delete the key</button>
      </Menu>
      {asking && <ExpiryDialog st={st} ttl={ttl} onClose={() => setAsking(false)} />}
    </>
  )
}

