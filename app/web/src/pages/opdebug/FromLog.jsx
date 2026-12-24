import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { Badge, Button, inputCls } from '../../components/ui.jsx'
import { readLine, howSure, lineMarker, baseName } from '../../lib/opdFind.js'
import { hasSource, operatorName } from '../../lib/opdShell.js'
import { useSourceApi, Failed, Overlay, CloseButton, PlaceButtons } from './findBits.jsx'

// FromLog: from a line of an operator's log to the statement that wrote it. The line may come from the
// live log or from another cluster's; one with a reconcileID also leads to its pass.
//
//   ctx, line (looked up at once), onClose: given, it is a dialog; without, a panel

const LEVEL = { error: 'danger', fatal: 'danger', panic: 'danger', dpanic: 'danger', warn: 'warning', info: 'accent', debug: 'muted' }

// passOf is the pass a line belongs to: the server's answer, or one on screen with the same reconcileID.
export function passOf(ctx, answer, id) {
  if (answer) return typeof answer === 'string' ? { id: answer } : answer
  if (!id) return null
  return (ctx.passes || []).find((p) => p.reconcileID === id || p.id === id) || null
}

export function Matches({ ctx, matches, msg, onOpen }) {
  return (
    <ul className="divide-y rounded-lg border" aria-label="Where it may be written">
      {matches.map((m, i) => {
        const sure = howSure(m.score)
        const place = `${baseName(m.file)}:${m.line}`
        return (
          <li key={`${m.file}:${m.line}:${i}`} className="px-3 py-2">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <button type="button" onClick={() => onOpen(m)} title={`${m.file}:${m.line}`} className="min-w-0 truncate font-mono text-xs font-semibold text-primary hover:underline">{place}</button>
              {m.func && <span className="min-w-0 truncate font-mono text-[11px] text-muted" title={m.func}>{m.func.split('.').pop()}</span>}
              <Badge tone={sure.tone}>{sure.word}, {sure.pct}%</Badge>
              <span className="ml-auto flex shrink-0 items-center">
                <PlaceButtons ctx={ctx} marker={(k) => lineMarker(k, m.file, m.line, msg)} name={place} words="this line" />
                <Button size="sm" variant="outline" onClick={() => onOpen(m)}>Open</Button>
              </span>
            </div>
            {m.says && !['wrote', 'wrapped'].includes(m.kind) && <p className="mt-0.5 text-[11px] text-muted">{m.says}</p>}
            {m.text && <pre className="mt-1 overflow-x-auto whitespace-pre font-mono text-[11px] text-fg">{m.text.trim()}</pre>}
          </li>
        )
      })}
    </ul>
  )
}

export function FromLogView({ ctx, line = '', onDone, first = null }) {
  const api = useSourceApi(ctx)
  const [text, setText] = useState(line)
  const [r, setR] = useState(first || { data: null, error: '', busy: false, of: '' })
  const find = async (t) => {
    if (!t.trim() || !api) return
    setR({ data: null, error: '', busy: true, of: t })
    try { const data = await api.fromLog(t); setR((x) => (x.of === t ? { data, error: '', busy: false, of: t } : x)) } catch (e) { setR((x) => (x.of === t ? { data: null, error: e.message, busy: false, of: t } : x)) }
  }
  useEffect(() => { setText(line); if (line) find(line) }, [line, api]) // eslint-disable-line react-hooks/exhaustive-deps
  const said = useMemo(() => readLine(r.of || text), [r.of, text])
  const pass = r.data ? passOf(ctx, r.data.pass, said.id) : null
  const open = (m) => { onDone?.(); ctx.goto({ file: m.file, line: m.line, func: m.func || undefined }) }
  const matches = r.data?.matches || []
  if (!hasSource(ctx.target)) return <p className="text-xs text-muted">DBCanvas has no source of {operatorName({ operator: ctx.target.operator })}, so a line of its log cannot be turned into code. Click a line in the operator log to see it whole, with the pass it belongs to.</p>
  return (
    <div className="space-y-3">
      <div>
        <textarea data-first aria-label="A line from an operator log" rows={3} spellCheck={false} value={text} onChange={(e) => setText(e.target.value)}
          onPaste={(e) => { if (text.trim()) return; const t = e.clipboardData?.getData('text') || ''; if (t.trim()) { e.preventDefault(); setText(t); find(t) } }}
          onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent?.isComposing) { e.preventDefault(); find(text) } }}
          placeholder="Paste a line from an operator log, of this cluster or another" className={`${inputCls} resize-y font-mono !text-[11px]`} />
        <div className="mt-1.5 flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={!text.trim() || r.busy || !api} onClick={() => find(text)}><Icon.Search size={13} /> {r.busy ? 'Looking…' : 'Find the code'}</Button>
          <span className="text-[11px] text-muted">The code of {ctx.target?.operatorVer ? `release ${ctx.target.operatorVer}` : 'this operator'} is searched. The line itself is not kept.</span>
        </div>
      </div>
      {r.of && said.msg && (
        <dl className="grid grid-cols-[72px_minmax(0,1fr)] gap-x-2 gap-y-1 text-xs">
          <dt className="text-muted">Message</dt><dd className="break-words text-fg">{said.level && <span className="mr-1.5"><Badge tone={LEVEL[said.level] || 'muted'}>{said.level}</Badge></span>}{said.msg}</dd>
          {said.err && <><dt className="text-muted">Error</dt><dd className="break-words text-danger">{said.err}</dd></>}
          {said.object && <><dt className="text-muted">Object</dt><dd className="break-words text-fg">{said.object}</dd></>}
          {said.id && <><dt className="text-muted">Pass</dt><dd className="text-fg">{pass
            ? <button type="button" onClick={() => { onDone?.(); ctx.openPass(pass.id) }} className="text-primary hover:underline">Open the pass that wrote it</button>
            : r.busy ? <span className="text-muted">Looking…</span> : <span className="text-muted">{r.data ? <>Its pass is not known here: it ran elsewhere, or before this page was watching. (reconcileID {said.id.slice(0, 8)})</> : ''}</span>}</dd></>}
        </dl>
      )}
      {r.error && <Failed what="The line could not be looked up:" error={r.error} onRetry={() => find(r.of)} />}
      {r.data && (matches.length ? <Matches ctx={ctx} matches={matches} msg={said.msg} onOpen={open} />
        : <p role="status" className="rounded-lg border px-3 py-2 text-xs text-muted">No statement in this release has this text. The line may come from another release, or from a library the operator uses: search its dependencies for a few of the words.</p>)}
    </div>
  )
}

export default function FromLog({ ctx, line = '', onClose, className = '' }) {
  if (!onClose) return <Panel id="fromlog" title="From a log line to the code" className={className} bodyClass="overflow-auto p-3"><FromLogView ctx={ctx} line={line} /></Panel>
  return (
    <Overlay label="From a log line to the code" onClose={onClose} wide="max-w-3xl">
      <div className="flex shrink-0 items-center justify-between border-b px-4 py-2.5"><h2 className="text-sm font-semibold text-fg">From a log line to the code</h2><CloseButton onClose={onClose} /></div>
      <div className="min-h-0 overflow-auto p-4"><FromLogView ctx={ctx} line={line} onDone={onClose} /></div>
    </Overlay>
  )
}
