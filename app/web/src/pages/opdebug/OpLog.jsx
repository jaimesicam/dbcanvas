import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { LEVELS, kvText, lineKey, linesOf, nameOf, passOfLine, passesInLog, plural, shortController } from '../../lib/opdPasses.js'
import { clockOf } from '../../lib/k8sLogs.js'
import { fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { boxCls, selectCls } from '../k8s/bits.jsx'
import { CopyText, small } from '../k8s/LogBits.jsx'
import { FindCode, Section, linkCls } from './passBits.jsx'

// OpLog: the operator's own log, live, newest at the foot. It keeps to the newest line until
// somebody scrolls up. A line opens to its fields, its pass and the code that wrote it.
//   ctx, controller   only the lines of that controller
//   embedded          in a pane that has its own head and height: it fills it

const MOST = 600 // lines drawn; the filters look through all of them
const WORD = { debug: 'Debug', info: 'Info', warn: 'Warning', error: 'Error' }
const TEXT = { error: 'text-danger', warn: 'text-warning', debug: 'text-muted' }

export default function OpLog({ ctx, controller = '', embedded = false, open: opened = '' }) {
  useTimeZone()
  const all = ctx.oplog || []
  const [level, setLevel] = useState('all')
  const [pass, setPass] = useState('')
  const [text, setText] = useState('')
  const [open, setOpen] = useState(opened)
  const [stick, setStick] = useState(true)
  const [seen, setSeen] = useState(null) // the last line there when the reader scrolled up
  const box = useRef(null)
  const passes = useMemo(() => passesInLog(all), [all])
  const lines = useMemo(() => linesOf(all, { level, reconcileID: pass, text, controller }), [all, level, pass, text, controller])
  const shown = useMemo(() => (lines.length > MOST ? lines.slice(-MOST) : lines), [lines])
  // The same line twice in one millisecond is two lines.
  const keys = useMemo(() => { const n = new Map(); return shown.map((l) => { const k = lineKey(l); n.set(k, (n.get(k) || 0) + 1); return n.get(k) > 1 ? `${k} ${n.get(k)}` : k }) }, [shown])
  // An open line is being read: new ones do not push it away.
  const follows = stick && !open
  const fresh = follows || !seen ? 0 : lines.length - 1 - lines.lastIndexOf(seen)

  useLayoutEffect(() => { if (follows && box.current) box.current.scrollTop = box.current.scrollHeight }, [shown, follows])
  // A pass whose lines have all gone from the page would leave the filter on nothing.
  useEffect(() => { if (pass && !all.some((l) => l.reconcileID === pass)) setPass('') }, [all, pass])

  const onScroll = (e) => {
    const el = e.currentTarget
    const end = el.scrollHeight - el.scrollTop - el.clientHeight < 8
    if (end !== stick) { setStick(end); if (!open) setSeen(end ? null : lines[lines.length - 1] || null) }
  }
  const filtered = level !== 'all' || pass || text.trim()
  const count = `${filtered ? `${lines.length.toLocaleString('en-US')} of ${plural(all.length, 'line')}` : plural(all.length, 'line')}${lines.length > MOST ? `, the last ${MOST} drawn` : ''}`
  const tools = (
    <div className="flex flex-wrap items-center gap-2">
      <select aria-label="Level" value={level} onChange={(e) => setLevel(e.target.value)} className={selectCls}>{LEVELS.map((l) => <option key={l.id} value={l.id}>{l.label}</option>)}</select>
      <select aria-label="Pass" value={pass} onChange={(e) => setPass(e.target.value)} className={`${selectCls} max-w-56`}>
        <option value="">Every pass</option>
        {passes.map((p) => <option key={p.id} value={p.id}>{fmtTime(p.first)} {shortController(p.controller)} {nameOf(p.object)} ({plural(p.n, 'line')}{p.errors ? `, ${plural(p.errors, 'error')}` : ''})</option>)}
      </select>
      <span className="w-40"><input type="search" value={text} onChange={(e) => setText(e.target.value)} placeholder="Find in the log" aria-label="Find in the log" className={boxCls} /></span>
    </div>
  )
  const body = (
    <div className={`relative ${embedded ? 'flex min-h-0 flex-1 flex-col' : ''}`}>
      <div ref={box} onScroll={onScroll} tabIndex={0} role="log" aria-live="off" aria-label="Operator log" className={`${embedded ? 'min-h-0 flex-1' : 'h-72'} overflow-auto overscroll-contain rounded-b-xl bg-bg outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40`}>
        {!shown.length && <p className="p-4 text-xs text-muted">{all.length ? 'No line passes these filters.' : 'No line yet. Many operators log only when something changes.'}</p>}
        {shown.map((l, i) => {
          const key = keys[i]
          return <Line key={key} ctx={ctx} line={l} open={open === key} onOpen={() => { if (follows) setSeen(lines[lines.length - 1] || null); setOpen(open === key ? '' : key) }} onPass={pass ? null : setPass} />
        })}
      </div>
      {!follows && <button type="button" onClick={() => { setOpen(''); setStick(true); setSeen(null) }} className={`${small} absolute bottom-3 left-1/2 -translate-x-1/2 shadow-lg`}>{fresh > 0 ? plural(fresh, 'new line') : 'To the newest'}</button>}
    </div>
  )
  if (embedded) return <><div className="flex shrink-0 flex-wrap items-center gap-3 border-b px-3 py-1">{tools}<span className="ml-auto text-[11px] text-muted">{count}</span></div>{body}</>
  return <Section id="opd-oplog" title="Operator log" sub={`${count}. A quiet pass writes nothing.`} action={tools}>{body}</Section>
}

function Line({ ctx, line: l, open, onOpen, onPass }) {
  const pass = open ? passOfLine(ctx.passes, l) : null
  const box = useRef(null)
  // The last line opens below the edge of the pane.
  useEffect(() => { if (open) box.current?.scrollIntoView?.({ block: 'nearest' }) }, [open])
  return (
    <div ref={box} className={`border-b border-border/50 ${open ? 'bg-surface' : ''}`}>
      <button type="button" aria-expanded={open} onClick={onOpen} className="grid w-full grid-cols-[5.5rem_3.75rem_minmax(0,1fr)] gap-x-2 px-3 py-0.5 text-left font-mono text-[11px] leading-[18px] hover:bg-surface2">
        <span className="text-muted" title={timeHover(l.at)}>{clockOf(l.at)}</span>
        <span className={`font-sans ${l.level === 'error' || l.level === 'warn' ? 'font-semibold' : ''} ${TEXT[l.level] || 'text-muted'}`}>{WORD[l.level] || 'Info'}</span>
        <span className="min-w-0 [overflow-wrap:anywhere]"><span className={TEXT[l.level] || 'text-fg'}>{l.msg}</span>{l.err && <span className="text-danger">: {l.err}</span>} <span className="text-muted">{kvText(l)}</span></span>
      </button>
      {open && (
        <div className="space-y-1.5 px-3 pb-2.5 pt-1 text-[11px]">
          <p className="text-muted">{[l.controller && `Controller ${l.controller}`, l.object, l.logger && `logger ${l.logger}`].filter(Boolean).join(' · ') || 'This line does not say which pass wrote it.'}</p>
          <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-surface2 p-2 font-mono text-[11px] text-fg [overflow-wrap:anywhere]">{l.raw || l.msg}</pre>
          <div className="flex flex-wrap items-start gap-x-4 gap-y-1">
            <FindCode ctx={ctx} line={l.raw || l.msg} />
            {l.reconcileID && onPass && <button type="button" className={linkCls} onClick={() => onPass(l.reconcileID)}>Only this pass</button>}
            {pass && <button type="button" className={linkCls} onClick={() => ctx.openPass(pass.id)}>Open the pass</button>}
            <CopyText text={l.raw || l.msg} title="Copy the line" />
          </div>
        </div>
      )}
    </div>
  )
}
