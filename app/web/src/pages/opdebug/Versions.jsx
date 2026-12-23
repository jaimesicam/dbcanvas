import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { Badge, inputCls } from '../../components/ui.jsx'
import { diffLines, diffStats } from '../../lib/scratch/diff.js'
import { goFile, GO_CLS } from '../../lib/opdGo.js'
import { sideBySide, wordDiff, foldSame, byVersion, changeWords } from '../../lib/opdFind.js'
import { useSourceApi, useLoad, Failed, Overlay, CloseButton, Choice, smallBtn } from './findBits.jsx'

// Versions: one function in the release that runs and in another one, side by side.
//
//   ctx, func (as Delve names it), onClose: given, it is a dialog; without, a panel

const SIGN = { gone: ['−', 'bg-danger/10', 'only in the other release'], new: ['+', 'bg-success/10', 'only in this release'], changed: ['~', 'bg-warning/10', 'changed'] }

const Coloured = ({ tokens }) => (tokens || []).map(([c, t], i) => <span key={i} className={GO_CLS[c] || ''}>{t}</span>)
const Marked = ({ parts, tone }) => parts.map((p, i) => (p.hit ? <mark key={i} className={`rounded-sm text-fg ${tone}`}>{p.text}</mark> : <span key={i}>{p.text}</span>))

// Compared draws both texts. old is the other release, on the left; now is the one that runs.
export function Compared({ old, now, oldName, nowName }) {
  const [all, setAll] = useState(false)
  const box = useRef(null)
  const at = useRef(-1)
  const { rows, stats } = useMemo(() => { const ops = diffLines(old.text, now.text); return { rows: sideBySide(ops), stats: diffStats(ops) } }, [old.text, now.text])
  const a = useMemo(() => goFile(old.text).lines, [old.text])
  const b = useMemo(() => goFile(now.text).lines, [now.text])
  const shown = useMemo(() => (all ? rows : foldSame(rows)), [rows, all])
  const same = !stats.added && !stats.removed
  const jump = (dir) => {
    const marks = [...box.current.querySelectorAll('[data-change]')]
    if (!marks.length) return
    at.current = (at.current + dir + marks.length) % marks.length
    marks[at.current].scrollIntoView({ block: 'center' })
  }
  useEffect(() => { at.current = -1 }, [shown])
  const cell = (r, side) => {
    const n = side === 'a' ? r.atA : r.atB
    const text = r[side]
    const from = (side === 'a' ? old.line : now.line) || 1
    const [sign, tint, word] = r.kind === 'same' ? [' ', '', ''] : r.kind === 'changed' ? SIGN.changed : text === undefined ? ['', 'bg-surface2/50', ''] : SIGN[r.kind]
    return (
      <div className={`flex min-w-0 ${tint} ${side === 'a' ? 'border-r' : ''}`}>
        <span className="w-11 shrink-0 select-none pr-1.5 text-right text-muted">{n ? from + n - 1 : ''}</span>
        <span className="w-4 shrink-0 select-none text-center font-semibold text-muted" title={word}>{sign}{word && <span className="sr-only">{word}</span>}</span>
        <code className="min-w-0 flex-1 whitespace-pre-wrap pr-2 font-mono text-fg [overflow-wrap:anywhere]" style={{ tabSize: 2 }}>
          {text === undefined ? '' : r.kind === 'changed' ? <Marked parts={r.words[side]} tone={side === 'a' ? 'bg-danger/25' : 'bg-success/25'} /> : <Coloured tokens={(side === 'a' ? a : b)[n - 1]} />}
        </code>
      </div>
    )
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5 text-[11px] text-muted">
        <span role="status">{same ? 'The two are the same, line for line.' : `${stats.added} ${stats.added === 1 ? 'line' : 'lines'} added, ${stats.removed} removed.`}</span>
        {!same && <span className="ml-auto flex items-center gap-1">
          <button type="button" className={smallBtn} onClick={() => jump(-1)} aria-label="Previous change">↑</button>
          <button type="button" className={smallBtn} onClick={() => jump(1)} aria-label="Next change">↓</button>
          <Choice label="Lines to show" value={all ? 'all' : 'changed'} onChange={(v) => setAll(v === 'all')} options={[['changed', 'What changed'], ['all', 'Whole function']]} />
        </span>}
      </div>
      <div className="grid shrink-0 grid-cols-2 border-b bg-surface2/60 text-[11px]">
        <span className="truncate border-r px-3 py-1" title={`${old.file}:${old.line}`}><b className="font-semibold text-fg">{oldName}</b> <span className="font-mono text-muted">{old.file}:{old.line}</span></span>
        <span className="truncate px-3 py-1" title={`${now.file}:${now.line}`}><b className="font-semibold text-fg">{nowName}, running</b> <span className="font-mono text-muted">{now.file}:{now.line}</span></span>
      </div>
      <div ref={box} tabIndex={0} role="region" aria-label={`${oldName} beside ${nowName}`} className="min-h-0 flex-1 overflow-auto py-1 text-[11px] leading-[18px] outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40">
        {shown.map((r, i) => {
          if (r.kind === 'fold') return <button key={`f${r.at}`} type="button" onClick={() => setAll(true)} className="block w-full border-y bg-surface2/50 px-3 py-0.5 text-left text-muted hover:text-fg">{r.count} lines are the same. Show the whole function</button>
          const row = r.kind === 'changed' ? { ...r, words: wordDiff(r.a, r.b) } : r
          return <div key={i} data-change={r.kind !== 'same' && shown[i - 1]?.kind !== undefined && ['same', 'fold'].includes(shown[i - 1].kind) ? '' : r.kind !== 'same' && i === 0 ? '' : undefined} className="grid grid-cols-2">{cell(row, 'a')}{cell(row, 'b')}</div>
        })}
      </div>
    </div>
  )
}

// Verdict says in one sentence what became of the function between the two releases.
export function Verdict({ data, version, current, versions }) {
  const { a, b, changedIn } = data
  if (!b?.text) return <p className="px-3 py-2 text-xs text-fg">It is not in {version}: it came later, or had another name there.</p>
  if (!a?.text) return <p className="px-3 py-2 text-xs text-fg">It is in {version}, but not in {current}, which runs.</p>
  if (changedIn.length) {
    const words = changeWords(changedIn, versions, version)
    return <p className="px-3 py-2 text-xs text-fg"><b className="font-semibold">This changed {words}.</b>{words.includes(' at the latest') && <span className="text-muted"> The releases between are not here yet: compare with one of them to know.</span>}</p>
  }
  if (a.text === b.text) return <p className="px-3 py-2 text-xs text-fg">It is the same in {version} and {current}.</p>
  return <p className="px-3 py-2 text-xs text-fg"><b className="font-semibold">This changed between {[version, current].sort((x, y) => byVersion(y, x)).join(' and ')}.</b></p>
}

export function VersionsView({ ctx, func }) {
  const api = useSourceApi(ctx)
  const [version, setVersion] = useState('')
  const list = useLoad(api ? () => api.versions() : null, [api], { fresh: ctx.src })
  const current = list.data?.current || ctx.target?.operatorVer || ''
  const others = useMemo(() => (list.data?.versions || []).filter((v) => v.version !== current).sort((a, b) => byVersion(a.version, b.version)), [list.data, current])
  // The release just before the one that runs is the first question.
  const near = useMemo(() => { const older = others.filter((v) => byVersion(v.version, current) > 0); return (older.find((v) => v.have) || older[0] || others[0])?.version || '' }, [others, current])
  const want = others.some((v) => v.version === version) ? version : others.find((v) => v.version === near)?.have ? near : ''
  const r = useLoad(api && want && func ? () => api.other(want, func) : null, [api, want, func], { fresh: `${want} ${func}` })
  const have = others.find((v) => v.version === want)?.have
  // Downloaded now, it is at hand from here on.
  const { retry } = list
  useEffect(() => { if (r.data && have === false) retry() }, [r.data, have, retry])
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-2">
        <span className="min-w-0 flex-1 truncate font-mono text-xs font-semibold text-fg" title={func}>{func?.split('/').pop()}</span>
        <label className="flex shrink-0 items-center gap-1.5 text-xs text-muted">Compare with
          <select className={`${inputCls} h-7 !w-auto !py-0 !text-xs`} value={want} disabled={!others.length} onChange={(e) => setVersion(e.target.value)}>
            {!want && <option value="">{list.busy ? 'Reading…' : others.length ? 'Choose a release' : 'No other release'}</option>}
            {others.map((v) => <option key={v.version} value={v.version}>{v.version}{v.have ? '' : ' (to be downloaded)'}</option>)}
          </select>
        </label>
        <Badge tone="muted">{current} runs</Badge>
      </div>
      {!func ? <p className="p-3 text-xs text-muted">Pick a function to compare.</p>
        : list.error ? <Failed what="The releases could not be listed:" error={list.error} onRetry={list.retry} />
          : !list.busy && !others.length ? <p className="p-3 text-xs text-muted">The source of no other release is at hand.</p>
            : r.error ? <Failed what={`${want} could not be read:`} error={r.error} onRetry={r.retry} />
              : !want && !list.busy ? <p className="p-3 text-xs text-muted">Choose a release to see this function there, beside the one that runs. Its source is downloaded from GitHub once and kept.</p>
              : want && !r.data ? <p role="status" className="p-3 text-xs text-muted">{have ? `Reading ${want}…` : `Downloading the source of ${want}. This takes a moment the first time.`}</p>
                : r.data && (
                  <>
                    <Verdict data={r.data} version={want} current={current} versions={list.data?.versions} />
                    {r.data.a?.text && r.data.b?.text ? <Compared key={want} old={r.data.b} now={r.data.a} oldName={want} nowName={current} /> : null}
                    {!r.data.b?.text && r.data.a?.file && <p className="px-3 pb-3"><button type="button" className={smallBtn} onClick={() => ctx.goto({ file: r.data.a.file, line: r.data.a.line, func })}><Icon.Code size={12} /> Open it in {current}</button></p>}
                  </>
                )}
    </div>
  )
}

export default function Versions({ ctx, func, onClose, className = 'min-h-[260px] flex-1' }) {
  if (!onClose) return <Panel id="versions" title="In another release" className={className} bodyClass="flex min-h-0 flex-1 flex-col"><VersionsView ctx={ctx} func={func} /></Panel>
  return (
    <Overlay label="The function in another release" onClose={onClose} wide="max-w-6xl" top="pt-[6vh]">
      <div className="flex shrink-0 items-center justify-between border-b px-4 py-2.5"><h2 className="text-sm font-semibold text-fg">In another release</h2><CloseButton onClose={onClose} /></div>
      <VersionsView ctx={ctx} func={func} />
    </Overlay>
  )
}
