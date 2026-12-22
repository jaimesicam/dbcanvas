// DocumentsView: a MongoDB result as documents, each a tree, or a few of them side by side with a
// line for each field path and what differs marked. Documents a find returned can be edited and
// deleted here; the changes are the same staged ones as in Results.
import { useMemo, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, inputCls } from '../ui.jsx'
import { copyText, fmtNumber, prettyJson } from '../../lib/dbxApi.js'
import { identityKey } from '../../lib/dbxText.js'
import { flatDocs } from '../../lib/dbxMongoShape.js'
import { ZoneSwitch, useZone } from './CellParts.jsx'
import { JsonNode } from './JsonTree.jsx'
import { TransposedView } from './RecordsView.jsx'
import { DocDialog, StagedBar, useStaging } from './Staging.jsx'

const parse = (d) => { try { return typeof d === 'string' ? JSON.parse(d) : d } catch { return d } }
const PAGE = 50

export function DocumentsView({ sets, raw, tab, conn, patch = () => {}, ensureSession, say = () => {}, onRun = () => {}, onOpenValue }) {
  const docs = useMemo(() => sets.flatMap((s) => s.documents || []).map(parse), [sets])
  const [q, setQ] = useState('')
  const [picked, setPicked] = useState(() => new Set())
  const [shown, setShown] = useState(PAGE)
  const [doc, setDoc] = useState(null) // {identity} while one is edited, null in it for a new one
  const zone = useZone()
  // Changes belong to one result. Of several, the one with the documents of a find.
  const set = sets.length === 1 ? sets[0] : null
  const st = useStaging({ tab: tab || {}, conn, set, detail: null, ofTable: false, patch })
  const flat = useMemo(() => (tab && tab.docsAside ? flatDocs(docs) : null), [docs, tab && tab.docsAside]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!docs.length) return <div className="p-6 text-sm text-muted">This result has no documents.</div>
  if (raw) return <pre className="h-full overflow-auto p-4 font-mono text-xs leading-relaxed">{prettyJson(JSON.stringify(docs))}</pre>

  const term = q.trim().toLowerCase()
  const aside = !!(tab && tab.docsAside)
  const list = docs.map((d, i) => ({ d, i })).filter(({ d }) => aside || !term || JSON.stringify(d).toLowerCase().includes(term))
  const pick = (i) => setPicked((p) => { const n = new Set(p); if (n.has(i)) n.delete(i); else n.add(i); return n })
  const can = !!st.stage
  const small = 'rounded-md border px-2 py-1 text-xs hover:bg-surface2'
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-2 py-1.5 text-xs">
        <div className="inline-flex overflow-hidden rounded-md border" role="group" aria-label="How to show the documents">
          {[[false, 'Documents', 'Each document as a tree'], [true, 'Transposed', 'A few documents side by side, field by field, what differs marked']].map(([v, label, title]) => (
            <button key={label} type="button" aria-pressed={aside === v} title={title} onClick={() => patch({ docsAside: v })}
              className={`px-2 py-1 ${v ? 'border-l' : ''} ${aside === v ? 'bg-surface2 font-medium text-fg' : 'text-muted hover:bg-surface2'}`}>{label}</button>
          ))}
        </div>
        <input aria-label={aside ? 'Find a field' : 'Filter documents'} value={q} onChange={(e) => setQ(e.target.value)} placeholder={aside ? 'Find a field' : 'Filter the documents here'} className={`${inputCls} w-44 py-1 text-xs`} />
        <span className="tabular-nums text-muted">{!aside && term ? `${fmtNumber(list.length)} of ${fmtNumber(docs.length)}` : fmtNumber(docs.length)} {docs.length === 1 ? 'document' : 'documents'}</span>
        {picked.size > 0 && <button type="button" className="text-primary hover:underline" onClick={() => setPicked(new Set())}>{picked.size} ticked, clear</button>}
        <span className="flex-1" />
        <ZoneSwitch columns={[{ semanticType: aside && flat.columns.some((c) => c.semanticType === 'datetime') ? 'datetime' : 'string' }]} engine="mongodb" />
        {can && <button type="button" className={small} onClick={() => setDoc({ identity: null })} title="Add one. It is staged with the other changes."><Icon.Plus size={12} className="inline" /> Document</button>}
      </div>
      <StagedBar st={st} tab={tab || {}} conn={conn} patch={patch} ensureSession={ensureSession} say={say} onWritten={() => onRun({ sql: set.statement })} />
      {aside ? (
        <TransposedView what="Document" zone={zone} rows={flat.rows} picked={picked} cur={0}
          cols={flat.columns.map((_, i) => i).filter((i) => !term || flat.columns[i].name.toLowerCase().includes(term))}
          ctx={{ columns: flat.columns, engine: 'mongodb', stage: null, link: null, onOpenValue }}
          onCopy={(n) => copyText(JSON.stringify(docs[n]))} />
      ) : (
        <div className="min-h-0 flex-1 overflow-auto p-2">
          {!list.length && <p className="p-4 text-sm text-muted">No document here holds that text.</p>}
          {list.slice(0, shown).map(({ d, i }) => {
            const id = can && d && d._id !== undefined ? { _id: d._id } : null
            const change = id ? st.staged.find((x) => x.key === identityKey(id)) : null
            return (
              <DocumentCard key={i} index={i} doc={d} change={change} picked={picked.has(i)} onPick={() => pick(i)}
                onEdit={id ? () => setDoc({ identity: id }) : null} onDelete={id ? () => st.stage.remove(set.rows[i]) : null} />
            )
          })}
          {list.length > shown && <Button size="sm" variant="subtle" onClick={() => setShown(shown + PAGE)}>Show {fmtNumber(Math.min(PAGE, list.length - shown))} more</Button>}
        </div>
      )}
      {doc && <DocDialog st={st} tab={tab} conn={conn} identity={doc.identity} ensureSession={ensureSession} onClose={() => setDoc(null)} />}
    </div>
  )
}

function DocumentCard({ index, doc, change, picked, onPick, onEdit, onDelete }) {
  const gone = !!change && change.op === 'delete'
  const cls = 'flex items-center gap-1 hover:text-fg'
  return (
    <div className={`mb-1.5 rounded-lg border bg-bg ${gone ? 'border-danger/50' : change ? 'border-warning/60' : ''}`}>
      <div className="flex items-center gap-3 border-b px-2 py-1 text-[11px] text-muted">
        <input type="checkbox" aria-label={`Tick document ${index + 1}, to compare it`} checked={picked} onChange={onPick} />
        <span>#{index + 1}</span>
        {gone ? <span className="text-danger">to be deleted</span> : change && <span className="text-warning">changed, not applied yet</span>}
        <span className="flex-1" />
        {onEdit && !gone && <button type="button" onClick={onEdit} className={cls} title="Edit this document"><Icon.Pencil size={11} /> Edit</button>}
        {onDelete && <button type="button" onClick={onDelete} className={cls} title={gone ? 'Keep this document' : 'Stage this document to be deleted'}><Icon.Trash size={11} /> {gone ? 'Keep' : 'Delete'}</button>}
        <button type="button" onClick={() => copyText(JSON.stringify(doc))} className={cls} title="Copy this document"><Icon.Copy size={11} /> Copy</button>
      </div>
      <div className={`p-2 font-mono text-xs ${gone ? 'opacity-60 line-through' : ''}`}>
        <JsonNode value={doc} name={null} depth={0} defaultOpen />
      </div>
    </div>
  )
}
