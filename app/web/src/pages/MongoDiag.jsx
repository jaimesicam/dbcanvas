import { OpenInExplorer } from '../components/dbx/OpenInExplorer.jsx'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Card, Button, Badge, inputCls, pageTabs, pageTab } from '../components/ui.jsx'
import { Icon } from '../components/Icons.jsx'
import { Hint } from '../components/Tooltip.jsx'
import { CopyButton as CopyBtn } from '../components/Secret.jsx'
import { useTimeZone } from '../lib/time.js'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { usePolling } from '../lib/usePolling.jsx'
import MdChart, { createBus, LEVEL_COLOR } from '../components/MdChart.jsx'
import {
  mdApi, clock, stamp, dur, num, fill, LEVEL_TONE, LEVEL_WORD, NODE_COLORS, SERIES_COLORS, STATE_COLOR,
  CHARTS, CHART_GROUPS, expandChart,
} from '../lib/mdApi.js'

// MongoDB Diagnosis — diagnostic data, logs and (soon) statements of one process or a
// whole cluster, read together.
//
// The page is built around one window in time. The timeline at the top chooses it; the
// account, the charts, the metric explorer and the log below all show that window, and a
// drag on any chart narrows it for all of them. Nothing on the page is a thinned copy of a
// longer line: every zoom is read again from the stored capture at the width it is drawn.

const LAST_KEY = 'dbcanvas.mongodiag.last'
const css = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()

// ------------------------------------------------------------------------------ series

// useSeries asks for expressions on processes over a window. The answer is keyed by
// process; a newer question cancels the display of an older answer.
function useSeries(wsId, nodes, exprs, win, n, on = true) {
  const [state, setState] = useState({ data: null, loading: false, err: null })
  const key = JSON.stringify([wsId, nodes, exprs.map((e) => [e.expr, e.alt]), win?.from, win?.to, n, on])
  useEffect(() => {
    if (!on || !wsId || !nodes.length || !exprs.length) { setState({ data: null, loading: false, err: null }); return undefined }
    let live = true
    setState((s) => ({ ...s, loading: true }))
    mdApi.series(wsId, nodes, exprs, win, n)
      .then((data) => live && setState({ data, loading: false, err: null }))
      .catch((e) => live && setState({ data: null, loading: false, err: e.message }))
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  return state
}

// toLines turns a series answer into what MdChart draws. One process: a line per
// expression. Several processes and one expression: a line per process.
function toLines(data, ws, nodeKeys, exprs) {
  if (!data) return { t: null, lines: [] }
  const keys = nodeKeys.filter((k) => data[k])
  if (!keys.length) return { t: null, lines: [] }
  const first = data[keys[0]]
  if (keys.length > 1 && exprs.length === 1) {
    return {
      t: first.t,
      lines: keys.map((k) => {
        const i = ws.nodes.findIndex((x) => x.key === k)
        const s = data[k].series[0]
        return { label: ws.nodes[i]?.label || k, v: s.err ? null : s.v, lo: s.lo, hi: s.hi, err: s.err, color: NODE_COLORS[i % NODE_COLORS.length], unit: s.unit }
      }),
    }
  }
  return {
    t: first.t,
    lines: first.series.map((s, i) => ({
      label: s.label || s.expr, v: s.err ? null : s.v, lo: s.lo, hi: s.hi, err: s.err, unit: s.unit,
      color: SERIES_COLORS[i % SERIES_COLORS.length], dashed: exprs[i]?.dashed,
    })),
  }
}

const hasData = (lines) => lines.some((l) => l.v && l.v.some((x) => x != null))

function ExprChart({ ws, nodeKeys, exprs, win, unit, marks, events, bus, onZoom, height = 132, n = 420 }) {
  const { data, loading, err } = useSeries(ws.id, nodeKeys, exprs, win, n)
  const { t, lines } = useMemo(() => toLines(data, ws, nodeKeys, exprs), [data, ws, nodeKeys, exprs])
  if (err) return <div className="px-2 py-6 text-center text-xs text-danger">{err}</div>
  if (!data && loading) return <div style={{ height }} className="animate-pulse rounded bg-surface2/60" />
  if (!t || !hasData(lines)) {
    return <div style={{ height: 48 }} className="flex items-center justify-center text-xs text-muted">Not recorded in this window{lines[0]?.err ? ` — ${lines[0].err}` : ''}</div>
  }
  const u = unit || lines.find((l) => l.unit)?.unit || ''
  return <MdChart t={t} series={lines} unit={u} from={win?.from} to={win?.to} marks={marks} events={events} bus={bus} onZoom={onZoom} height={height} />
}

// ---------------------------------------------------------------------------- timeline

function Timeline({ ws, reading, win, onWin, bus, focus, onFocus, compact, onMark }) {
  const wrap = useRef(null)
  const canvas = useRef(null)
  const [width, setWidth] = useState(0)
  const [tip, setTip] = useState(null)
  const drag = useRef(null)
  const hover = useRef(null)
  const nodes = ws.nodes.filter((n) => n.anatomy && (!compact || focus.includes(n.key)))
  const rowH = nodes.length > 10 ? 13 : 17
  const lane = 18
  const labelW = 118
  const H = lane + nodes.length * rowH + 20
  const from = ws.from
  const to = ws.to

  useEffect(() => {
    const el = wrap.current
    const ro = new ResizeObserver(() => setWidth(el.clientWidth))
    ro.observe(el)
    setWidth(el.clientWidth)
    return () => ro.disconnect()
  }, [])

  // The logs' warnings and errors over the whole capture, per process: a tick above each
  // row where its log had something to say.
  const [logLane, setLogLane] = useState(null)
  useEffect(() => {
    if (!ws.logBundle) { setLogLane(null); return undefined }
    let live = true
    fetch(`/api/logsummary/bundles/${ws.logBundle}/timeline?fromTs=${from}&toTs=${to}&buckets=400&sev=bad,warn`, { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : null)).then((d) => live && setLogLane(d)).catch(() => {})
    return () => { live = false }
  }, [ws.logBundle, from, to])
  const X = useCallback((t) => labelW + ((t - from) / Math.max(1, to - from)) * (width - labelW - 8), [from, to, width])
  const T = useCallback((x) => from + ((Math.min(width - 8, Math.max(labelW, x)) - labelW) / Math.max(1, width - labelW - 8)) * (to - from), [from, to, width])

  const draw = () => {
    const cv = canvas.current
    if (!cv || !width) return
    const dpr = window.devicePixelRatio || 1
    cv.width = Math.round(width * dpr)
    cv.height = Math.round(H * dpr)
    const g = cv.getContext('2d')
    g.setTransform(dpr, 0, 0, dpr, 0, 0)
    g.clearRect(0, 0, width, H)
    const fg = css('--fg')
    const muted = css('--muted')
    const border = css('--border')
    g.font = '11px var(--ui-text, sans-serif)'
    g.textBaseline = 'middle'
    // Findings lane: what happened, at a glance.
    // What holds for most of the window is said in the account; on the lane it would
    // hide everything else.
    const whole = new Set((reading?.findings || []).filter((f) => f.rule === 'overcommit' || f.rule === 'forecast' || f.rule.startsWith('setting') || f.to - f.from > 0.6 * ((win?.to || to) - (win?.from || from))).map((f) => f.id))
    const roots = (reading?.findings || []).filter((f) => !whole.has(f.id) && (!f.cause || whole.has(f.cause)) && (f.worst || f.level) !== 'info')
    for (const f of roots) {
      const a = X(f.from)
      const b = Math.max(a + 3, X(f.to))
      g.fillStyle = css(LEVEL_COLOR[f.worst || f.level])
      g.globalAlpha = 0.85
      g.fillRect(a, 4, b - a, 8)
      g.globalAlpha = 1
    }
    g.fillStyle = muted
    g.textAlign = 'left'
    g.fillText('findings', 6, 8)
    nodes.forEach((n, i) => {
      const y = lane + i * rowH
      const mid = y + rowH / 2
      const a = n.anatomy
      const on = focus.includes(n.key)
      g.fillStyle = on ? fg : muted
      g.font = `${on ? '600 ' : ''}11px var(--ui-text, sans-serif)`
      g.textAlign = 'left'
      g.fillText(n.label.length > 16 ? `${n.label.slice(0, 15)}…` : n.label, 6, mid)
      // Where there are samples at all.
      const segs = []
      let cur = a.from
      for (const gp of a.gaps || []) { if (gp[1] - gp[0] >= 3) { segs.push([cur, gp[0]]); cur = gp[1] } }
      segs.push([cur, a.to])
      const h = rowH - 7
      const paint = (f0, t0, color, alpha) => {
        for (const [s0, s1] of segs) {
          const lo = Math.max(f0, s0)
          const hi = Math.min(t0, s1)
          if (hi <= lo) continue
          g.fillStyle = color
          g.globalAlpha = alpha
          g.fillRect(X(lo), mid - h / 2, Math.max(1.5, X(hi) - X(lo)), h)
        }
        g.globalAlpha = 1
      }
      if (a.spells?.length) {
        for (const sp of a.spells) paint(sp.from, sp.to, STATE_COLOR[sp.name] || '#868E96', 0.85)
      } else {
        paint(a.from, a.to, '#22B8CF', 0.75)
      }
      // Start-up, lighter: described, not judged.
      ;(a.starts || []).forEach((st, k) => {
        const e = a.startupEnd?.[k] ?? st
        g.fillStyle = css('--surface')
        g.globalAlpha = 0.55
        g.fillRect(X(Math.max(st, from)), mid - h / 2, Math.max(1, X(e) - X(Math.max(st, from))), h)
        g.globalAlpha = 1
      })
      // Its log's warnings and errors, as ticks above the row.
      if (logLane && n.logSrc >= 0) {
        const bw = Math.max(1.5, (X(to) - X(from)) / 400)
        for (const bk of logLane.buckets || []) {
          if (bk.src !== n.logSrc || bk.bad + bk.warn === 0) continue
          g.fillStyle = css(bk.bad > 0 ? '--danger' : '--warning')
          g.globalAlpha = Math.min(0.9, 0.35 + 0.15 * Math.log2(1 + bk.bad + bk.warn))
          g.fillRect(X(bk.ts), mid - h / 2 - 2.5, bw, 2)
        }
        g.globalAlpha = 1
      }
      // This process's own findings, as a line under its row.
      for (const f of reading?.findings || []) {
        if (f.node !== n.label || f.level === 'info' || whole.has(f.id)) continue
        g.fillStyle = css(LEVEL_COLOR[f.level])
        g.fillRect(X(f.from), mid + h / 2 + 1, Math.max(2, X(f.to) - X(f.from)), 2)
      }
      for (const ev of reading?.events || []) {
        if (ev.node !== n.label || ev.level === 'info') continue
        const x = X(ev.t)
        g.fillStyle = css(LEVEL_COLOR[ev.level] || '--info')
        g.beginPath(); g.moveTo(x, mid - h / 2 - 3); g.lineTo(x + 3.5, mid - h / 2 + 2); g.lineTo(x - 3.5, mid - h / 2 + 2); g.closePath(); g.fill()
      }
    })
    // Marks: a light band over their stretch and a flag at the top of the lane.
    const yAxis0 = lane + nodes.length * rowH + 2
    for (const m of ws.marks || []) {
      const a = X(m.from)
      const b = Math.max(a + 2, X(m.to))
      g.fillStyle = css('--primary')
      g.globalAlpha = 0.07
      g.fillRect(a, 0, b - a, yAxis0)
      g.globalAlpha = 0.9
      g.fillRect(a, 0, 2, 14)
      g.beginPath(); g.moveTo(a + 2, 0); g.lineTo(a + 9, 3.5); g.lineTo(a + 2, 7); g.closePath(); g.fill()
      g.globalAlpha = 1
    }
    // Axis.
    const yAxis = lane + nodes.length * rowH + 2
    g.strokeStyle = border
    g.beginPath(); g.moveTo(labelW, yAxis + 0.5); g.lineTo(width - 8, yAxis + 0.5); g.stroke()
    g.font = '10px var(--ui-mono, monospace)'
    g.fillStyle = muted
    g.textAlign = 'center'
    g.textBaseline = 'top'
    const steps = [10, 30, 60, 300, 600, 1800, 3600, 7200, 21600, 43200, 86400, 172800, 604800]
    const step = steps.find((s) => (to - from) / s <= (width - labelW) / 90) || 604800
    for (let t = Math.ceil(from / step) * step; t <= to; t += step) {
      const x = X(t)
      g.fillText(clock(t).replace(/:00$/, ''), x, yAxis + 4)
      g.fillRect(x, yAxis, 1, 3)
    }
    // The window: everything outside it is dimmed.
    if (win) {
      const a = X(win.from)
      const b = X(win.to)
      g.fillStyle = css('--bg')
      g.globalAlpha = 0.62
      g.fillRect(labelW, 0, Math.max(0, a - labelW), yAxis)
      g.fillRect(b, 0, Math.max(0, width - 8 - b), yAxis)
      g.globalAlpha = 1
      g.strokeStyle = css('--primary')
      g.lineWidth = 1.5
      g.strokeRect(a + 0.5, 1.5, Math.max(2, b - a), yAxis - 3)
      g.lineWidth = 1
    }
    if (drag.current?.b != null) {
      const a = Math.min(drag.current.a, drag.current.b)
      const b = Math.max(drag.current.a, drag.current.b)
      g.fillStyle = css('--primary')
      g.globalAlpha = 0.2
      g.fillRect(a, 0, b - a, yAxis)
      g.globalAlpha = 1
    }
    if (hover.current != null) {
      const x = Math.round(X(hover.current)) + 0.5
      if (x >= labelW) {
        g.strokeStyle = fg
        g.globalAlpha = 0.5
        g.beginPath(); g.moveTo(x, 0); g.lineTo(x, yAxis); g.stroke()
        g.globalAlpha = 1
      }
    }
  }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(draw)
  useEffect(() => bus.on((t) => { hover.current = t; draw() }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [bus, width, reading, win, focus, ws, compact, logLane])
  // ws.marks changes redraw through ws itself.

  const local = (ev) => ev.clientX - canvas.current.getBoundingClientRect().left
  const rowAt = (ev) => Math.floor((ev.clientY - canvas.current.getBoundingClientRect().top - lane) / rowH)
  const move = (ev) => {
    const x = local(ev)
    if (drag.current) { drag.current.b = Math.max(labelW, x); draw(); return }
    if (x < labelW) { setTip(null); return }
    const t = T(x)
    bus.emit(t)
    const near = (to - from) / Math.max(1, width - labelW) * 5
    const evs = (reading?.events || []).filter((e) => Math.abs(e.t - t) <= near).slice(0, 4)
    const fs = (reading?.findings || []).filter((f) => !f.cause && f.rule !== 'overcommit' && f.rule !== 'forecast' && !f.rule.startsWith('setting') && f.level !== 'info' && t >= f.from - near && t <= f.to + near).slice(0, 3)
    const ri = rowAt(ev)
    const rn = ri >= 0 && ri < nodes.length ? nodes[ri] : null
    let logs = null
    if (rn && logLane && rn.logSrc >= 0) {
      const bw = (to - from) / 400
      const bk = (logLane.buckets || []).find((b) => b.src === rn.logSrc && t >= b.ts && t < b.ts + bw)
      if (bk && bk.bad + bk.warn > 0) logs = { node: rn.label, bad: bk.bad, warn: bk.warn }
    }
    const ms = (ws.marks || []).filter((m) => t >= m.from - near && t <= m.to + near).slice(0, 2)
    setTip({ x, t, evs, fs, logs, ms })
  }
  const up = (ev) => {
    const d = drag.current
    drag.current = null
    if (!d) return
    const x = local(ev)
    if (d.b != null && Math.abs(x - d.a) > 5) {
      const a = T(Math.min(d.a, x))
      const b = T(Math.max(d.a, x))
      onWin({ from: a, to: b })
    } else if (d.a < labelW) {
      const i = rowAt(ev)
      if (nodes[i]) onFocus(nodes[i].key, ev.metaKey || ev.ctrlKey || ev.shiftKey)
    } else if (onMark && ev.clientY - canvas.current.getBoundingClientRect().top < lane) {
      // A click on a mark's flag opens its view.
      const t = T(x)
      const near = (to - from) / Math.max(1, width - labelW) * 8
      const m = (ws.marks || []).find((k) => Math.abs(k.from - t) <= near || (t >= k.from && t <= k.to))
      if (m) onMark(m)
    }
    draw()
  }
  return (
    <div ref={wrap} className="relative select-none">
      <canvas
        ref={canvas} style={{ width: '100%', height: H, display: 'block', cursor: 'crosshair' }}
        onMouseMove={move}
        onMouseLeave={() => { setTip(null); if (!drag.current) bus.emit(null) }}
        onMouseDown={(ev) => { if (ev.button === 0) drag.current = { a: local(ev), b: null } }}
        onMouseUp={up} onDoubleClick={() => onWin(null)}
      />
      {tip && (
        <div
          className="pointer-events-none absolute z-30 max-w-[420px] rounded-md border bg-surface px-2 py-1.5 text-[11px] shadow-lg"
          style={{ top: H - 6, ...(tip.x > width / 2 ? { right: width - tip.x } : { left: tip.x }) }}
        >
          <div className="font-mono text-muted">{clock(tip.t)}</div>
          {(tip.ms || []).map((m) => <div key={m.id} className="text-primary">✎ {m.text.length > 120 ? `${m.text.slice(0, 120)}…` : m.text}</div>)}
          {tip.fs.map((f) => <div key={f.id} className={f.level === 'crit' ? 'text-danger' : 'text-warning'}>{f.title}</div>)}
          {tip.evs.map((e, i) => <div key={i} className="text-fg"><span className="text-muted">{e.node}</span> {e.title}</div>)}
          {tip.logs && <div className="text-fg"><span className="text-muted">{tip.logs.node}'s log:</span> {[tip.logs.bad && `${tip.logs.bad} error${tip.logs.bad === 1 ? '' : 's'}`, tip.logs.warn && `${tip.logs.warn} warning${tip.logs.warn === 1 ? '' : 's'}`].filter(Boolean).join(', ')} here; the Logs tab has them</div>}
        </div>
      )}
    </div>
  )
}

// ------------------------------------------------------------------------------ account

function LevelDot({ level }) {
  const c = level === 'crit' ? 'bg-danger' : level === 'warn' ? 'bg-warning' : 'bg-muted/60'
  return <span className={`mt-[5px] inline-block h-2 w-2 shrink-0 rounded-full ${c}`} />
}

// nodeSource is where a statement of a process opens in the Database Explorer.
const nodeSource = (n, label) => ({ from: 'MongoDB Diagnosis', name: n?.label || label || '', stackId: n?.nodeId ? n.stackId : 0, nodeId: n?.nodeId || '' })

// StatementNote is the statement a finding is put down to: what it did, its shape, and
// the index its filter asks for where one can be read off.
export function StatementNote({ s, open }) {
  const coll = (s.ns || '').split('.').slice(1).join('.')
  const index = s.index && coll && !coll.startsWith('$') ? `db.getSiblingDB(${JSON.stringify(s.ns.split('.')[0])}).getCollection(${JSON.stringify(coll)}).createIndex(${s.index})` : ''
  return (
    <div className="mt-2 rounded-lg border bg-bg/40 px-3 py-2">
      <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium uppercase tracking-wide text-muted">
        <Icon.Table size={11} /> The statement, from the {s.source === 'profiler' ? 'profiler' : 'log'}
        <OpenInExplorer {...open} className="ml-auto normal-case tracking-normal" engine="mongodb" text={s.sample} op={s.op} ns={s.ns} title={`${s.op} ${s.ns}`} note="It is the slowest run of its shape." />
      </div>
      <p className="text-[13px] leading-relaxed text-fg">{s.sentence}</p>
      {s.shape && s.shape !== '{}' && (
        <pre className="mt-1.5 max-h-28 overflow-auto whitespace-pre-wrap break-words rounded bg-surface2 px-2 py-1.5 font-mono text-[11.5px] leading-snug text-fg">{s.op} {s.ns} {s.shape}</pre>
      )}
      {s.indexNote && <p className="mt-1.5 text-[12.5px] leading-relaxed text-fg">{s.indexNote}</p>}
      {index && (
        <div className="mt-1.5 flex items-start gap-2">
          <pre className="min-w-0 flex-1 overflow-auto whitespace-pre-wrap break-words rounded bg-surface2 px-2 py-1.5 font-mono text-[11.5px] leading-snug text-fg">{index}</pre>
          <CopyBtn text={index} />
        </div>
      )}
    </div>
  )
}

function FindingCard({ f, byId, ws, bus, onWin, onExplain, onStatements, onNote, depth = 0, startOpen = false }) {
  const [open, setOpen] = useState(startOpen)
  const kids = (f.explains || []).map((id) => byId[id]).filter(Boolean)
  const node = ws.nodes.find((n) => n.label === f.node)
  const pad = Math.max(60, (f.to - f.from) * 0.6)
  const view = { from: Math.max(ws.from, f.from - pad), to: Math.min(ws.to, f.to + pad) }
  const marks = [{ from: f.from, to: f.to, level: f.level }]
  return (
    <div className={`${depth ? 'border-l-2 pl-3' : 'rounded-xl border bg-surface'} ${depth ? (f.level === 'crit' ? 'border-danger/40' : f.level === 'warn' ? 'border-warning/40' : 'border-border') : ''}`}>
      <button type="button" className={`flex w-full items-start gap-2 text-left ${depth ? 'py-1.5' : 'px-4 py-3'}`} onClick={() => setOpen((o) => !o)}>
        <LevelDot level={depth ? f.level : (f.worst || f.level)} />
        <span className="min-w-0 flex-1">
          <span className={`${depth ? 'text-[13px]' : 'text-sm font-semibold'} text-fg`}>{f.title}</span>
          <span className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
            {f.node && <span className="rounded bg-surface2 px-1.5 py-0.5 text-fg">{f.node}</span>}
            {(f.witnesses || []).length > 0 && <span>also seen by {f.witnesses.join(', ')}</span>}
            <span>{f.scope === 'process' ? 'this process' : `the ${f.scope}`}</span>
            <span>·</span><span>{f.confidence}</span>
            {f.unconfirmed && <Hint text="This rule's thresholds have not been checked against a lab run yet."><span className="rounded bg-warning/15 px-1.5 py-0.5 text-warning">first threshold</span></Hint>}
            {kids.length > 0 && <span className="rounded bg-primary/15 px-1.5 py-0.5 text-primary">explains {kids.length} more</span>}
          </span>
        </span>
        <span className="shrink-0 pt-0.5 text-muted"><Icon.Chevron size={14} style={{ transform: open ? 'rotate(90deg)' : 'none' }} /></span>
      </button>
      {open && (
        <div className={depth ? 'pb-2' : 'border-t px-4 py-3'}>
          {f.detail && <p className="text-[13px] leading-relaxed text-fg">{f.detail}</p>}
          {f.statement && <StatementNote s={f.statement} open={nodeSource(node, f.node)} />}
          {f.action && <p className="mt-2 text-[13px] leading-relaxed text-muted"><span className="font-medium text-fg">What to do. </span>{f.action}</p>}
          <div className="mt-2 flex flex-wrap gap-2">
            <Button size="sm" variant="outline" onClick={() => onWin(view)}><Icon.Search size={12} /> Zoom everything here</Button>
            {onNote && <Button size="sm" variant="ghost" onClick={() => onNote({ from: f.from, to: f.to, text: `${fill(f.title)}: `, finding: f.id })}><Icon.Pencil size={12} /> Note this</Button>}
            {node?.capture && <Button size="sm" variant="outline" onClick={() => onExplain(node.key, { from: f.from, to: f.to })}><Icon.Sparkles size={12} /> What else moved</Button>}
            {onStatements && ['scan', 'cache-read', 'conflicts', 'latency', 'queue', 'errors', 'evict-app', 'timeouts', 'sort-spill', 'index-build', 'shard-skew', 'stmt-scan', 'stmt-plan'].includes(f.rule) && (
              <Button size="sm" variant="outline" onClick={() => onStatements({ from: f.from, to: f.to })}><Icon.Table size={12} /> Statements of this span</Button>

            )}
          </div>
          {node?.capture && (f.evidence || []).length > 0 && (
            <div className="mt-3 grid gap-3 lg:grid-cols-2">
              {f.evidence.map((ev) => (
                <div key={ev.expr} className="rounded-lg border bg-bg/40 p-2">
                  <div className="mb-1 px-1 text-[12px] text-muted">{ev.label}</div>
                  <ExprChart ws={ws} nodeKeys={[node.key]} exprs={[ev]} win={view} unit={ev.unit} marks={marks} bus={bus} onZoom={(a, b) => onWin(a == null ? null : { from: a, to: b })} height={110} />
                </div>
              ))}
            </div>
          )}
          {kids.length > 0 && (
            <div className="mt-3">
              <div className="mb-1 text-[11px] font-medium uppercase tracking-wide text-muted">What it explains</div>
              <div className="space-y-0.5">
                {kids.map((k) => <FindingCard key={k.id} f={k} byId={byId} ws={ws} bus={bus} onWin={onWin} onExplain={onExplain} onStatements={onStatements} onNote={onNote} depth={depth + 1} />)}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// Headroom is how close each resource of one process came to its limit in the window.
function Headroom({ ws, reading, focus }) {
  const withHead = ws.nodes.filter((n) => reading?.nodes?.[n.key]?.headroom?.length)
  const [pick, setPick] = useState(null)
  if (withHead.length === 0) return null
  const node = withHead.find((n) => n.key === pick) || withHead.find((n) => n.key === focus?.[0]) || withHead.find((n) => n.kind !== 'mongos') || withHead[0]
  const rows = reading.nodes[node.key].headroom
  // A full cache is the engine working as meant: it is drawn, not coloured as a warning.
  const toneOf = (h) => (h.key === 'cache' ? 'var(--primary)' : h.peak >= 0.9 ? 'var(--danger)' : h.peak >= 0.75 ? 'var(--warning)' : 'var(--success)')
  return (
    <Card title="Headroom" subtitle="How close each resource came to its limit in this window: the bar is its typical level, the tick its peak">
      {withHead.length > 1 && (
        <select className={`${inputCls} mb-2 w-full px-2 py-1 text-xs`} value={node.key} onChange={(e) => setPick(e.target.value)}>
          {withHead.map((n) => <option key={n.key} value={n.key}>{n.label}</option>)}
        </select>
      )}
      <div className="space-y-2">
        {rows.map((h) => (h.key === 'oplog' ? (
          <div key={h.key} className="text-[12px]" title={h.note}>
            <div className="flex justify-between"><span className="text-fg">{h.label}</span><span className="font-mono text-fg">{dur(h.peak)}</span></div>
            <p className="text-[11px] leading-snug text-muted">{h.note}</p>
          </div>
        ) : (
          <div key={h.key} className="text-[12px]" title={h.note || `${h.label}: typically ${Math.round(h.typical * 100)}%, at most ${Math.round(h.peak * 100)}% of ${h.limit}`}>
            <div className="flex justify-between gap-2"><span className="truncate text-fg">{h.label}{h.scope === 'host' && <span className="text-muted"> (host)</span>}</span><span className="shrink-0 font-mono text-muted">{Math.round(h.typical * 100)}% · <span style={{ color: toneOf(h) }}>{Math.round(h.peak * 100)}%</span></span></div>
            <div className="relative mt-0.5 h-1.5 rounded bg-surface2">
              <div className="h-1.5 rounded" style={{ width: `${Math.min(100, h.typical * 100)}%`, background: toneOf(h), opacity: 0.55 }} />
              <div className="absolute top-[-2px] h-[10px] w-[2px] rounded" style={{ left: `calc(${Math.min(100, h.peak * 100)}% - 1px)`, background: toneOf(h) }} />
            </div>
            {h.note && <p className="mt-0.5 text-[11px] leading-snug text-muted">{h.note}</p>}
            <div className="text-[10.5px] text-muted">of {h.limit}</div>
          </div>
        )))}
      </div>
    </Card>
  )
}

// Marks is what the person noted on this workspace: each opens the view it was made in.
function Marks({ ws, onMark, onNote }) {
  const marks = ws.marks || []
  return (
    <Card title="Marks" subtitle={marks.length ? 'What you noted; each opens the window, tab and processes it was made in' : 'Note a window or a finding to come back to it, or to hand it on'}>
      {marks.length === 0 && <p className="text-[12px] text-muted">None yet. "Note this window" above, or "Note this" on a finding.</p>}
      <div className="space-y-2">
        {marks.map((m) => (
          <div key={m.id} className="rounded-lg border bg-bg/40 px-2.5 py-2 text-[12px]">
            <div className="flex items-center gap-2">
              <button type="button" className="font-mono text-[11px] text-primary hover:underline" onClick={() => onMark(m)}>{clock(m.from)} – {clock(m.to)}</button>
              <span className="text-[10.5px] text-muted">{dur(m.to - m.from)}{m.focus?.length ? ` · ${m.focus.join(', ')}` : ''}</span>
              <button type="button" className="ml-auto text-[11px] text-muted hover:text-fg" onClick={() => onNote(m)}>edit</button>
            </div>
            <p className="mt-0.5 whitespace-pre-wrap text-fg">{m.text}</p>
          </div>
        ))}
      </div>
    </Card>
  )
}

function Account({ ws, reading, bus, onWin, onExplain, onStatements, win, focus, onNote, onMark }) {
  if (!reading) return <div className="py-10 text-center text-sm text-muted">Reading…</div>
  const byId = Object.fromEntries(reading.findings.map((f) => [f.id, f]))
  const roots = reading.findings.filter((f) => !f.cause || !byId[f.cause])
  const raised = roots.filter((f) => (f.worst || f.level) !== 'info')
  const notes = roots.filter((f) => (f.worst || f.level) === 'info')
  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_340px]">
      <div className="space-y-3">
        <Card>
          <div className="space-y-2 text-[13.5px] leading-relaxed text-fg">
            {reading.account.map((s, i) => <p key={i} className={i === 0 ? 'font-medium' : ''}>{s}</p>)}
          </div>
          {win && <p className="mt-3 text-xs text-muted">This is the reading of the window {clock(win.from)} to {clock(win.to)} ({dur(win.to - win.from)}), judged at {dur(Object.values(reading.nodes)[0]?.step || 1)} a step. Double-click the timeline for the whole capture.</p>}
        </Card>
        {raised.length === 0 && (
          <div className="rounded-xl border border-success/40 bg-success/10 px-4 py-3 text-sm text-fg">
            Nothing held long enough, with enough behind it, to be a finding. Start-up is described above and is not judged.
          </div>
        )}
        {raised.map((f, i) => <FindingCard key={f.id} f={f} byId={byId} ws={ws} bus={bus} onWin={onWin} onExplain={onExplain} onStatements={onStatements} onNote={onNote} startOpen={i === 0} />)}
        {notes.length > 0 && (
          <div className="pt-1">
            <div className="mb-1 text-[11px] font-medium uppercase tracking-wide text-muted">Work that was going on</div>
            <div className="space-y-2">{notes.map((f) => <FindingCard key={f.id} f={f} byId={byId} ws={ws} bus={bus} onWin={onWin} onExplain={onExplain} onNote={onNote} />)}</div>
          </div>
        )}
      </div>
      <div className="space-y-4">
      <Marks ws={ws} onMark={onMark} onNote={onNote} />
      <Headroom ws={ws} reading={reading} focus={focus} />
      <Card title="Events" subtitle="Things with a moment, in order">
        {reading.events.length === 0 && <p className="text-xs text-muted">None in this window.</p>}
        <ol className="space-y-2">
          {reading.events.map((e, i) => (
            <li key={i} className="flex gap-2 text-[12px]" onMouseEnter={() => bus.emit(e.t)} onMouseLeave={() => bus.emit(null)}>
              <button type="button" className="shrink-0 font-mono text-muted hover:text-primary" title="Zoom to a minute around this" onClick={() => onWin({ from: Math.max(ws.from, e.t - 60), to: Math.min(ws.to, e.t + 60) })}>
                {clock(e.t)}
              </button>
              <span className="min-w-0">
                <span className={e.level === 'crit' ? 'text-danger' : e.level === 'warn' ? 'text-warning' : 'text-fg'}>{e.title}</span>
                {e.node && <span className="ml-1 text-muted">{e.node}</span>}
                {e.detail && <span className="block text-muted">{e.detail}</span>}
              </span>
            </li>
          ))}
        </ol>
      </Card>
      </div>
    </div>
  )
}

// ------------------------------------------------------------------------------- charts

function ChartsTab({ ws, focus, win, bus, onWin, reading }) {
  const node = ws.nodes.find((n) => n.key === focus[0]) || ws.nodes.find((n) => n.capture)
  const [group, setGroup] = useState('all')
  const compare = focus.length > 1
  const defs = useMemo(() => CHARTS.map((c) => ({ ...c, exprs: expandChart(c, node ? { ...node, disks: node.anatomy?.disks } : null) })).filter((c) => c.exprs.length), [node])
  // One request for every chart of the process: the capture is decoded once for all of them.
  const flat = useMemo(() => defs.flatMap((c) => c.exprs.map((e) => ({ label: e.label, expr: e.expr, alt: e.alt, unit: e.unit || '' }))), [defs])
  const keys = compare ? focus : node ? [node.key] : []
  const { data, loading, err } = useSeries(ws.id, keys, flat, win, 420, !!node)
  const marks = useMemo(() => (reading?.findings || []).filter((f) => f.level !== 'info' && !f.cause && f.rule !== 'overcommit' && f.rule !== 'forecast' && !f.rule.startsWith('setting') && (!node || f.node === node.label || f.scope !== 'process'))
    .map((f) => ({ from: f.from, to: f.to, level: f.level })), [reading, node])
  if (!node) return <p className="py-8 text-center text-sm text-muted">No process with diagnostic data to chart.</p>
  let off = 0
  const cards = defs.map((c) => {
    const start = off
    off += c.exprs.length
    const slice = (k) => (data?.[k] ? { ...data[k], series: data[k].series.slice(start, start + c.exprs.length) } : null)
    let lines = []
    let t = null
    if (data) {
      if (compare && c.exprs.length === 1) {
        const d = Object.fromEntries(keys.map((k) => [k, slice(k)]).filter(([, v]) => v))
        ;({ t, lines } = toLines(d, ws, keys, c.exprs))
      } else {
        const d = slice(node.key)
        ;({ t, lines } = toLines(d ? { [node.key]: d } : null, ws, [node.key], c.exprs))
      }
    }
    return { c, t, lines, ok: t && hasData(lines) }
  })
  const groups = CHART_GROUPS.filter((g) => cards.some((x) => x.c.group === g && x.ok))
  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center gap-2 text-xs">
        <span className="text-muted">Showing</span>
        <span className="rounded bg-surface2 px-2 py-1 font-medium text-fg">{compare ? `${focus.length} processes overlaid where a chart has one line` : node.label}</span>
        <span className="text-muted">· click a name on the timeline to change, {navigator.platform.includes('Mac') ? '⌘' : 'Ctrl'}-click to add one</span>
        <span className="ml-auto flex gap-1">
          {['all', ...groups].map((g) => (
            <button key={g} type="button" onClick={() => setGroup(g)} className={`rounded-full px-2.5 py-1 ${group === g ? 'bg-primary text-primary-fg' : 'bg-surface2 text-fg hover:opacity-80'}`}>{g === 'all' ? 'All' : g}</button>
          ))}
        </span>
      </div>
      {err && <p className="text-sm text-danger">{err}</p>}
      {loading && !data && <div className="h-40 animate-pulse rounded-xl bg-surface2/60" />}
      {groups.filter((g) => group === 'all' || group === g).map((g) => (
        <section key={g} className="mb-5">
          <h3 className="mb-2 text-[11px] font-semibold uppercase tracking-wider text-muted">{g}</h3>
          <div className="grid gap-3 md:grid-cols-2 2xl:grid-cols-3">
            {cards.filter((x) => x.c.group === g && x.ok).map(({ c, t, lines }) => (
              <div key={c.id} className="rounded-xl border bg-surface p-3">
                <div className="mb-1 flex items-baseline gap-2">
                  <span className="text-[13px] font-semibold text-fg">{c.title}</span>
                  <Hint text={c.why}><span className="cursor-help text-[11px] text-muted">why</span></Hint>
                </div>
                <MdChart t={t} series={lines} unit={c.unit || lines.find((l) => l.unit)?.unit || ''} from={win?.from ?? ws.from} to={win?.to ?? ws.to}
                  marks={marks} bus={bus} onZoom={(a, b) => onWin(a == null ? null : { from: a, to: b })} />
              </div>
            ))}
          </div>
        </section>
      ))}
      {data && groups.length === 0 && <p className="py-8 text-center text-sm text-muted">Nothing to draw in this window.</p>}
    </div>
  )
}

// ------------------------------------------------------------------------------ explore

function Explore({ ws, focus, win, bus, onWin, explainReq, clearExplain }) {
  const node = ws.nodes.find((n) => n.key === (explainReq?.node || focus[0]) && n.capture) || ws.nodes.find((n) => n.capture)
  const pinKey = `dbcanvas.mongodiag.pins.${ws.id}`
  const [pins, setPins] = useState(() => { try { return JSON.parse(localStorage.getItem(pinKey)) || [] } catch { return [] } })
  const [q, setQ] = useState('')
  const [prefix, setPrefix] = useState('')
  const [moving, setMoving] = useState(true)
  const [cat, setCat] = useState(null)
  const [expr, setExpr] = useState('')
  const [moved, setMoved] = useState(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState(null)
  useEffect(() => { try { localStorage.setItem(pinKey, JSON.stringify(pins)) } catch { /* private mode */ } }, [pins, pinKey])
  useEffect(() => {
    if (!node) return undefined
    let live = true
    const h = setTimeout(() => mdApi.catalogue(ws.id, node.key, q, prefix, moving).then((c) => live && setCat(c)).catch(() => {}), 150)
    return () => { live = false; clearTimeout(h) }
  }, [ws.id, node, q, prefix, moving])
  const pin = (label, e, unit) => setPins((p) => (p.some((x) => x.expr === e) ? p : [{ label, expr: e, unit: unit || '' }, ...p]))
  const runExplain = useCallback((w) => {
    if (!node || !w) return
    setBusy(true); setErr(null)
    mdApi.explain(ws.id, node.key, w).then(setMoved).catch((e) => setErr(e.message)).finally(() => setBusy(false))
  }, [ws.id, node])
  useEffect(() => { if (explainReq) { runExplain(explainReq.win); } }, [explainReq, runExplain])
  if (!node) return <p className="py-8 text-center text-sm text-muted">No process with diagnostic data to explore.</p>
  const ew = explainReq?.win || win
  return (
    <div className="grid gap-4 xl:grid-cols-[380px_minmax(0,1fr)]">
      <div className="space-y-3">
        <Card title="Every metric" subtitle={cat ? `${node.label}: ${cat.total.toLocaleString()} recorded, ${cat.moving.toLocaleString()} ever changed` : node.label}>
          <div className="relative">
            <span className="pointer-events-none absolute left-2.5 top-2.5 text-muted"><Icon.Search size={14} /></span>
            <input className={`${inputCls} w-full py-2 pl-8 pr-2 text-sm`} placeholder="Search: cache dirty, oplog, tcp retrans…" value={q} onChange={(e) => setQ(e.target.value)} />
          </div>
          <label className="mt-2 flex items-center gap-2 text-xs text-muted">
            <input type="checkbox" checked={moving} onChange={(e) => setMoving(e.target.checked)} /> only metrics that changed
            {prefix && <button type="button" className="ml-auto rounded bg-primary/15 px-1.5 py-0.5 text-primary" onClick={() => setPrefix('')}>{prefix} ×</button>}
          </label>
          {cat && !q && !prefix && (
            <div className="mt-2 flex max-h-28 flex-wrap gap-1 overflow-auto">
              {cat.families.filter((f) => !moving || f.moving).map((f) => (
                <button key={f.prefix} type="button" className="rounded bg-surface2 px-1.5 py-0.5 text-[11px] text-fg hover:opacity-80" onClick={() => setPrefix(f.prefix)}>
                  {f.prefix.replace('serverStatus.', '')} <span className="text-muted">{moving ? f.moving : f.count}</span>
                </button>
              ))}
            </div>
          )}
          <div className="mt-2 max-h-[420px] overflow-auto rounded-lg border">
            {(cat?.entries || []).map((m) => (
              <button key={m.name} type="button" className="flex w-full items-baseline gap-2 border-b px-2 py-1.5 text-left text-[12px] last:border-b-0 hover:bg-surface2" onClick={() => pin(m.name, m.expr, m.class === 'counter' ? `${m.unit}/s` : m.unit)}>
                <span className="min-w-0 flex-1 break-words text-fg">{m.name}</span>
                <span className="shrink-0 font-mono text-[10.5px] text-muted">{m.class === 'counter' ? 'rate' : m.class}</span>
              </button>
            ))}
            {cat && cat.matched > cat.entries.length && <div className="px-2 py-1.5 text-[11px] text-muted">{(cat.matched - cat.entries.length).toLocaleString()} more match; narrow the search.</div>}
            {cat && cat.entries.length === 0 && <div className="px-2 py-3 text-center text-xs text-muted">No metric matches.</div>}
          </div>
        </Card>
        <Card title="An expression" subtitle={'rate("a") / rate("b") — metric names in double quotes'}>
          <form onSubmit={(e) => { e.preventDefault(); if (expr.trim()) { pin(expr.trim(), expr.trim()); setExpr('') } }} className="flex gap-2">
            <input className={`${inputCls} min-w-0 flex-1 px-2 py-2 font-mono text-xs`} placeholder={'rate("serverStatus.opcounters.query")'} value={expr} onChange={(e) => setExpr(e.target.value)} />
            <Button size="sm" type="submit">Chart</Button>
          </form>
          <p className="mt-2 text-[11px] leading-relaxed text-muted">rate, peak, min, max, sum, and + − × ÷. A metric name alone is its value; lag(1) is seconds member 1 is behind.</p>
        </Card>
      </div>
      <div className="space-y-4">
        <Card
          title="What moved in this window"
          subtitle={ew ? `${node.label}, ${clock(ew.from)} to ${clock(ew.to)} (${dur(ew.to - ew.from)}), against the stretch just before` : 'Choose a window on the timeline or drag across a chart first'}
          action={<span className="flex gap-2">
            {explainReq && <Button size="sm" variant="ghost" onClick={() => { clearExplain(); setMoved(null) }}>Use the page's window</Button>}
            <Button size="sm" disabled={!ew || busy} why="Choose a window first" onClick={() => runExplain(ew)}>{busy ? 'Ranking…' : 'Rank every metric'}</Button>
          </span>}
        >
          {err && <p className="text-sm text-danger">{err}</p>}
          {!moved && !err && <p className="text-[13px] leading-relaxed text-muted">Every metric that changed is compared between the window and a baseline, counters as rates, and ranked by how far outside its own usual range it went. It is how to find what you did not know to look for.</p>}
          {moved && (
            <div>
              <p className="mb-2 text-xs text-muted">{moved.compared.toLocaleString()} metrics compared with {clock(moved.baseFrom)} to {clock(moved.baseTo)}. {moved.rows.length === 0 ? (moved.note || 'None stood out.') : `${moved.rows.length} stood out, strongest first. "First" is when each left its usual range: an order, not a cause.`}</p>
              <div className="mb-2 flex flex-wrap gap-1">
                {moved.families.slice(0, 14).map((f) => <span key={f.family} className="rounded bg-surface2 px-1.5 py-0.5 text-[11px] text-fg">{f.family.replace('serverStatus.', '')} <span className="text-muted">{f.count}</span></span>)}
              </div>
              <div className="max-h-[360px] overflow-auto rounded-lg border">
                <table className="w-full text-[12px]">
                  <thead className="sticky top-0 bg-surface text-left text-[11px] text-muted"><tr><th className="px-2 py-1.5">Metric</th><th className="px-2 py-1.5 text-right">Before</th><th className="px-2 py-1.5 text-right">In the window</th><th className="px-2 py-1.5 text-right">First</th></tr></thead>
                  <tbody>
                    {moved.rows.map((r) => (
                      <tr key={r.name} className="cursor-pointer border-t hover:bg-surface2" onClick={() => pin(r.name, r.expr, r.unit)}>
                        <td className="break-all px-2 py-1.5 text-fg"><span className={r.up ? 'text-danger' : 'text-accent'}>{r.up ? '▲' : '▼'}</span> {r.name}</td>
                        <td className="whitespace-nowrap px-2 py-1.5 text-right font-mono text-muted">{num(r.base, r.unit)}</td>
                        <td className="whitespace-nowrap px-2 py-1.5 text-right font-mono text-fg">{num(r.win, r.unit)}</td>
                        <td className="whitespace-nowrap px-2 py-1.5 text-right font-mono text-muted">{r.firstAt ? clock(r.firstAt) : ''}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </Card>
        {pins.length === 0 && <p className="rounded-xl border border-dashed px-4 py-8 text-center text-sm text-muted">Click a metric, or a row of "what moved", to chart it here. Charts stay with this workspace.</p>}
        {pins.map((p) => (
          <div key={p.expr} className="rounded-xl border bg-surface p-3">
            <div className="mb-1 flex items-start gap-2">
              <span className="min-w-0 flex-1 break-all font-mono text-[12px] text-fg">{p.label}</span>
              <button type="button" className="text-muted hover:text-danger" title="Remove" onClick={() => setPins((x) => x.filter((y) => y.expr !== p.expr))}><Icon.Close size={13} /></button>
            </div>
            <ExprChart ws={ws} nodeKeys={focus.length > 1 ? focus : [node.key]} exprs={[p]} win={win} unit={p.unit} bus={bus}
              marks={explainReq ? [{ from: explainReq.win.from, to: explainReq.win.to, level: 'info' }] : []}
              onZoom={(a, b) => onWin(a == null ? null : { from: a, to: b })} height={150} />
          </div>
        ))}
      </div>
    </div>
  )
}

// --------------------------------------------------------------------------------- logs

const SEV_CLASS = { crit: 'bg-danger', bad: 'bg-danger', error: 'bg-danger', warn: 'bg-warning', warning: 'bg-warning', notice: 'bg-accent', info: 'bg-muted/50', good: 'bg-success' }

function LogsTab({ ws, win, focus, bus, onWin, onStale }) {
  const [q, setQ] = useState('')
  const [sev, setSev] = useState('notable')
  const [only, setOnly] = useState(false)
  const [res, setRes] = useState(null)
  const [err, setErr] = useState(null)
  const [open, setOpen] = useState(null)
  const asked = useRef(null)
  const node = ws.nodes.find((n) => n.key === focus[0])
  const src = only && node ? node.logSrc : -1
  useEffect(() => {
    if (!ws.logBundle) return undefined
    let live = true
    const h = setTimeout(() => {
      mdApi.logEvents(ws.logBundle, { from: win?.from, to: win?.to, src, q, sev: sev === 'notable' ? 'bad,warn,notice,good' : sev === 'bad' ? 'bad' : '' })
        .then((r) => live && (setRes(r), setErr(null)))
        .catch((e) => {
          if (!live) return
          // The logs are held by the running DBCanvas: after it restarts they are read
          // again from the workspace under a new name, which asking for the workspace gives.
          if (onStale && asked.current !== ws.logBundle) { asked.current = ws.logBundle; onStale(); return }
          setErr(e.message)
        })
    }, 200)
    return () => { live = false; clearTimeout(h) }
  }, [ws.logBundle, win, src, q, sev])
  if (!ws.logBundle) {
    return <p className="rounded-xl border border-dashed px-4 py-8 text-center text-sm text-muted">No log was read with this workspace. Read the cluster again with logs, or upload the mongod.log beside its diagnostic.data.</p>
  }
  const label = (i) => ws.nodes.find((n) => n.logSrc === i)?.label || `log ${i}`
  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="relative">
          <span className="pointer-events-none absolute left-2.5 top-2.5 text-muted"><Icon.Search size={14} /></span>
          <input className={`${inputCls} w-72 py-2 pl-8 pr-2 text-sm`} placeholder="Search the lines of this window" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        {[['notable', 'Notable'], ['bad', 'Errors'], ['all', 'Every line']].map(([k, w]) => (
          <button key={k} type="button" onClick={() => setSev(k)} className={`rounded-full px-2.5 py-1 text-xs ${sev === k ? 'bg-primary text-primary-fg' : 'bg-surface2 text-fg'}`}>{w}</button>
        ))}
        {node && node.logSrc >= 0 && <label className="flex items-center gap-1.5 text-xs text-muted"><input type="checkbox" checked={only} onChange={(e) => setOnly(e.target.checked)} /> only {node.label}</label>}
        <span className="ml-auto text-xs text-muted">{res ? `${res.matched.toLocaleString()} of ${res.total.toLocaleString()} records${win ? ` between ${clock(win.from)} and ${clock(win.to)}` : ''}` : ''}</span>
      </div>
      {err && <p className="text-sm text-danger">{err}</p>}
      <div className="overflow-hidden rounded-xl border bg-surface">
        {(res?.events || []).map((e) => (
          <div key={e.no} className="border-b last:border-b-0" onMouseEnter={() => bus.emit(e.ts)} onMouseLeave={() => bus.emit(null)}>
            <button type="button" className="flex w-full items-start gap-2 px-3 py-1.5 text-left text-[12px] hover:bg-surface2" onClick={() => setOpen(open === e.no ? null : e.no)}>
              <span className={`mt-1.5 inline-block h-1.5 w-1.5 shrink-0 rounded-full ${SEV_CLASS[e.sev] || 'bg-muted/50'}`} />
              <span className="w-[68px] shrink-0 font-mono text-muted">{clock(e.ts)}</span>
              <span className="w-[84px] shrink-0 truncate text-muted">{label(e.src)}</span>
              <span className="min-w-0 flex-1">
                <span className="font-medium text-fg">{e.label}</span>
                {e.repeat > 1 && <span className="ml-1 rounded bg-surface2 px-1 text-[10.5px] text-muted">×{e.repeat}</span>}
                <span className="ml-2 break-all text-muted">{(e.message || '').slice(0, open === e.no ? 4000 : 180)}</span>
              </span>
            </button>
            {open === e.no && (
              <div className="space-y-1 bg-bg/50 px-3 py-2 pl-[178px] text-[12px]">
                {e.meaning && <p className="text-fg">{e.meaning}</p>}
                {e.detail && <pre className="whitespace-pre-wrap break-all font-mono text-[11px] text-muted">{e.detail}</pre>}
                <Button size="sm" variant="outline" onClick={() => onWin({ from: Math.max(ws.from, e.ts - 60), to: Math.min(ws.to, e.ts + 60) })}>Zoom everything to a minute around this line</Button>
              </div>
            )}
          </div>
        ))}
        {res && res.events.length === 0 && <p className="px-4 py-8 text-center text-sm text-muted">No log record matches in this window.</p>}
        {!res && !err && <div className="h-32 animate-pulse bg-surface2/60" />}
      </div>
      {res && res.matched > res.events.length && <p className="mt-2 text-xs text-muted">Showing the first {res.events.length}. Narrow the window or the search for the rest.</p>}
    </div>
  )
}

// --------------------------------------------------------------------------- statements

// mergeShapes adds the same statement shape across processes.
const TIME_PARTS = ['queued', 'locks', 'writeConcern', 'cache', 'storage', 'disk', 'planning', 'cpu', 'other']

function mergeShapes(nodes) {
  const by = new Map()
  for (const n of nodes) {
    for (const s of n.stats?.digest || []) {
      const k = s.key
      const member = { label: n.label, ops: s.ops, millis: s.millis, maxMs: s.maxMs, docsExamined: s.docsExamined, returned: s.returned, plan: (s.plans || [])[0]?.name || '', hist: s.hist || [], time: s.time }
      // Runs carry their plan by name: the index is each process's own.
      const runs = (s.runs || []).map((r) => ({ ...r, planName: r.plan >= 0 ? s.planSpans?.[r.plan]?.plan || '' : '' }))
      const m = by.get(k)
      if (!m) {
        by.set(k, { ...s, plans: [...(s.plans || [])], where: [n.label], members: [member], runs, planSpans: (s.planSpans || []).map((p) => ({ ...p })), sampleKey: n.key, time: s.time ? { ...s.time } : null })
        continue
      }
      for (const f of ['ops', 'millis', 'waitedMs', 'cpuNanos', 'docsExamined', 'keysExamined', 'returned', 'bytesRead', 'timeReadingMicros', 'collscans', 'inMemSorts', 'spilled', 'writeConflicts']) m[f] = (m[f] || 0) + (s[f] || 0)
      if (s.maxMs > m.maxMs) { m.maxMs = s.maxMs; m.sample = s.sample; m.sampleKey = n.key }
      m.firstTs = Math.min(m.firstTs, s.firstTs)
      m.lastTs = Math.max(m.lastTs, s.lastTs)
      for (const p of s.plans || []) { const q = m.plans.find((x) => x.name === p.name); if (q) q.ops += p.ops; else m.plans.push({ ...p }) }
      for (const p of s.planSpans || []) {
        const q = m.planSpans.find((x) => x.plan === p.plan)
        if (q) { q.ops += p.ops; q.millis += p.millis; q.docsExamined += p.docsExamined; q.first = Math.min(q.first, p.first); q.last = Math.max(q.last, p.last) } else m.planSpans.push({ ...p })
      }
      if (s.time) {
        if (!m.time) m.time = { ...s.time }
        else { for (const f of ['total', ...TIME_PARTS]) m.time[f] = (m.time[f] || 0) + (s.time[f] || 0); m.time.cpuKnown = m.time.cpuKnown && s.time.cpuKnown; m.time.scaled = m.time.scaled || s.time.scaled }
      }
      for (const r of runs) {
        const q = m.runs.find((x) => Math.abs(x.t - r.t) < 1e-3)
        if (!q) { m.runs.push(r); continue }
        q.avgMs = (q.avgMs * q.ops + r.avgMs * r.ops) / (q.ops + r.ops)
        q.ops += r.ops
        if (r.maxMs > q.maxMs) { q.maxMs = r.maxMs; q.planName = r.planName }
      }
      if (!m.index && s.index) m.index = s.index
      if (!m.indexNote && s.indexNote) m.indexNote = s.indexNote
      m.where.push(n.label)
      m.members.push(member)
    }
  }
  for (const m of by.values()) {
    m.runs.sort((a, b) => a.t - b.t)
    m.planSpans.sort((a, b) => a.first - b.first)
  }
  return [...by.values()]
}

// histP reads a percentile back from a shape's duration histogram: four buckets per
// doubling, bucket b holding durations up to 2^((b+1)/4) - 1 ms.
function histP(hist, p) {
  const total = hist.reduce((a, [, n]) => a + n, 0)
  if (!total) return null
  let run = 0
  for (const [b, n] of hist) {
    run += n
    if (run >= p * total) return Math.pow(2, (b + 1) / 4) - 1
  }
  return null
}

const TIME_LOOK = {
  queued: ['Queued for admission', 'var(--color-node-5)', 'Most of its time it was queued for admission: the server was already running as many operations as it lets in at once. The queue is the cause of the wait, not this statement.'],
  locks: ['Waiting for locks', 'var(--danger)', 'Most of its time it waited for locks other operations held: what held them is in the operations that ran at the same time.'],
  writeConcern: ['Waiting for the write concern', 'var(--warning)', 'Most of its time it waited for other members to acknowledge the write (the write concern). Their lag, their disks and the network to them are the usual reason; a primary too starved to send them its oplog is the other.'],
  cache: ['Evicting from the cache', 'var(--color-node-4)', 'Most of its time it was evicting pages from the cache itself before it could go on: the cache was too full of changes not yet written.'],
  storage: ['Other storage-engine waits', 'var(--color-node-3)', 'Most of its time it waited inside the storage engine.'],
  disk: ['Reading from disk', 'var(--info)', 'Most of its time it was reading from disk: what it needs is not in the cache. Fewer documents examined (an index) or a larger cache are the two ways out.'],
  planning: ['Choosing a plan', 'var(--color-node-2)', 'Most of its time went on choosing a plan: the plan cache does not keep one for it, or keeps replanning.'],
  cpu: ['On the CPU', 'var(--primary)', 'Most of its time it was on the CPU: it does a lot of work each run (documents examined, sorting, computing). Examining fewer documents is what makes it cheaper.'],
  other: ['Not attributed', 'var(--muted)', 'Most of its time is not attributed by the server: yields, sending results to the client, or work it does not count.'],
}

function TimeSplit({ t }) {
  if (!t || !t.total) return null
  const parts = TIME_PARTS.map((k) => [k, t[k] || 0]).filter(([, v]) => v > 0.005 * t.total)
  const [top] = [...parts].sort((a, b) => b[1] - a[1])
  return (
    <div className="mt-3">
      <div className="mb-1 text-[11px] font-medium uppercase tracking-wide text-muted">Where its time went</div>
      <div className="flex h-3 overflow-hidden rounded bg-surface2">
        {parts.map(([k, v]) => <div key={k} className="h-3" title={`${TIME_LOOK[k][0]}: ${num(v, 'ms')} (${(100 * v / t.total).toFixed(1)}%)`} style={{ width: `${100 * v / t.total}%`, background: TIME_LOOK[k][1] }} />)}
      </div>
      <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-muted">
        {parts.map(([k, v]) => <span key={k} className="inline-flex items-center gap-1"><span className="inline-block h-2 w-2 rounded-sm" style={{ background: TIME_LOOK[k][1] }} />{TIME_LOOK[k][0]} {(100 * v / t.total).toFixed(v / t.total < 0.1 ? 1 : 0)}%</span>)}
      </div>
      {top && top[1] >= 0.5 * t.total && <p className="mt-1.5 text-[12.5px] leading-relaxed text-fg">{TIME_LOOK[top[0]][2]}</p>}
      <p className="mt-1 text-[11px] text-muted">From what the server recorded for each run{t.cpuKnown ? '' : '; this server does not report CPU time, so it is inside "not attributed"'}{t.scaled ? '; the parts overlapped and are scaled to the whole' : ''}.</p>
    </div>
  )
}

// RunsChart is a shape's executions over the window: the slowest of each slice as a bar,
// coloured by the plan it used, and the mean as a tick.
function RunsChart({ s, from, to }) {
  const runs = s.runs || []
  if (runs.length < 2 || !(to > from)) return null
  const names = (s.planSpans || []).map((p) => p.plan)
  const colours = ['var(--primary)', 'var(--warning)', 'var(--danger)', 'var(--color-node-3)', 'var(--color-node-4)']
  const colour = (name) => (names.indexOf(name) >= 0 ? colours[names.indexOf(name) % colours.length] : 'var(--primary)')
  const top = Math.max(...runs.map((r) => r.maxMs), 1)
  const W = 1000
  const H = 70
  const bw = Math.max(2, (W / 120) * 0.8)
  return (
    <div className="mt-3">
      <div className="mb-1 flex items-baseline gap-2 text-[11px] text-muted"><span className="font-medium uppercase tracking-wide">Its runs over the window</span><span>slowest of each slice, up to {num(top, 'ms')}; the tick is the mean</span></div>
      <svg viewBox={`0 0 ${W} ${H + 14}`} className="h-[84px] w-full" preserveAspectRatio="none">
        <line x1="0" x2={W} y1={H + 0.5} y2={H + 0.5} stroke="var(--border)" />
        {runs.map((r, i) => {
          const x = ((r.t - from) / (to - from)) * W
          const h = Math.max(1.5, (r.maxMs / top) * (H - 4))
          const ya = H - Math.max(0, (r.avgMs / top) * (H - 4))
          return (
            <g key={i}>
              <title>{`${clock(r.t)}: ${r.ops} run${r.ops === 1 ? '' : 's'}, slowest ${num(r.maxMs, 'ms')}, mean ${num(r.avgMs, 'ms')}${r.planName ? `, ${r.planName}` : ''}`}</title>
              <rect x={x - bw / 2} y={H - h} width={bw} height={h} fill={colour(r.planName)} opacity="0.75" />
              <line x1={x - bw / 2 - 1} x2={x + bw / 2 + 1} y1={ya} y2={ya} stroke="var(--fg)" strokeWidth="1.2" />
            </g>
          )
        })}
        <text x="2" y={H + 12} fontSize="10" fill="var(--muted)">{clock(from)}</text>
        <text x={W - 2} y={H + 12} fontSize="10" fill="var(--muted)" textAnchor="end">{clock(to)}</text>
      </svg>
      {names.length > 1 && <div className="mt-0.5 flex flex-wrap gap-x-3 text-[11px] text-muted">{names.map((n) => <span key={n} className="inline-flex items-center gap-1"><span className="inline-block h-2 w-2 rounded-sm" style={{ background: colour(n) }} /><span className="font-mono">{n}</span></span>)}</div>}
    </div>
  )
}

function PlanHistory({ s }) {
  // EOF is no plan at all (nothing to read, or a collection that did not exist yet).
  const spans = (s.planSpans || []).filter((p) => p.plan !== 'EOF')
  if (spans.length < 2) return null
  const mean = (p) => p.millis / Math.max(1, p.ops)
  const best = [...spans].sort((a, b) => mean(a) - mean(b))[0]
  return (
    <div className="mt-3">
      <div className="mb-1 text-[11px] font-medium uppercase tracking-wide text-muted">Plans it ran with</div>
      <table className="w-full text-[12px]">
        <thead className="text-left text-[11px] text-muted"><tr><th className="py-1 pr-2">Plan</th><th className="px-2 py-1">First</th><th className="px-2 py-1">Last</th><th className="px-2 py-1 text-right">Runs</th><th className="px-2 py-1 text-right">Mean</th><th className="px-2 py-1 text-right">Examined per run</th></tr></thead>
        <tbody>
          {spans.map((p) => (
            <tr key={p.plan} className="border-t">
              <td className="max-w-[360px] truncate py-1 pr-2 font-mono text-fg" title={p.plan}>{p.plan}</td>
              <td className="px-2 py-1 font-mono text-muted">{clock(p.first)}</td><td className="px-2 py-1 font-mono text-muted">{clock(p.last)}</td>
              <td className="px-2 py-1 text-right font-mono text-fg">{p.ops.toLocaleString()}</td>
              <td className={`px-2 py-1 text-right font-mono ${p === best ? 'text-success' : 'text-fg'}`}>{num(mean(p), 'ms')}</td>
              <td className="px-2 py-1 text-right font-mono text-muted">{num(p.docsExamined / Math.max(1, p.ops))}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mt-1 text-[12px] leading-relaxed text-fg">
        The same statement ran with {spans.length} plans in this window{spans[1].first > spans[0].last ? `, and changed at ${clock(spans[1].first)}` : ', in turns'}. {mean(best) * 2 < Math.max(...spans.map(mean)) ? `${best.plan} was the fastest by far; a plan cache that keeps choosing another is worth a look (planCacheListFilters, or a hint).` : 'Their costs are close.'}
      </p>
    </div>
  )
}

function MembersOfShape({ s }) {
  const ms = s.members || []
  if (ms.length < 2) return null
  const mean = (m) => m.millis / Math.max(1, m.ops)
  const means = ms.map(mean)
  const lo = Math.min(...means)
  return (
    <div className="mt-3">
      <div className="mb-1 text-[11px] font-medium uppercase tracking-wide text-muted">On each process</div>
      <table className="w-full text-[12px]">
        <thead className="text-left text-[11px] text-muted"><tr><th className="py-1 pr-2">Process</th><th className="px-2 py-1 text-right">Runs</th><th className="px-2 py-1 text-right">Mean</th><th className="px-2 py-1 text-right">p95</th><th className="px-2 py-1 text-right">Slowest</th><th className="px-2 py-1 text-right">Examined / returned</th><th className="px-2 py-1">Plan</th></tr></thead>
        <tbody>
          {ms.map((m) => {
            const slow = mean(m) > 3 * lo && mean(m) - lo > 20
            return (
              <tr key={m.label} className="border-t">
                <td className="py-1 pr-2 text-fg">{m.label}</td>
                <td className="px-2 py-1 text-right font-mono text-fg">{m.ops.toLocaleString()}</td>
                <td className={`px-2 py-1 text-right font-mono ${slow ? 'text-danger' : 'text-fg'}`}>{num(mean(m), 'ms')}</td>
                <td className="px-2 py-1 text-right font-mono text-muted">{histP(m.hist, 0.95) == null ? '—' : num(histP(m.hist, 0.95), 'ms')}</td>
                <td className="px-2 py-1 text-right font-mono text-muted">{num(m.maxMs, 'ms')}</td>
                <td className="px-2 py-1 text-right font-mono text-muted">{m.docsExamined ? `${num(m.docsExamined)} / ${num(m.returned)}` : '—'}</td>
                <td className="max-w-[220px] truncate px-2 py-1 font-mono text-[11px] text-muted" title={m.plan}>{m.plan}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
      {(() => {
        const plans = new Set(ms.map((m) => m.plan).filter(Boolean))
        const slowest = ms.reduce((a, m) => (mean(m) > mean(a) ? m : a), ms[0])
        if (plans.size > 1) return <p className="mt-1 text-[12px] text-fg">The processes do not use the same plan for it: each keeps its own plan cache, and statistics differ between members.</p>
        if (mean(slowest) > 3 * lo && mean(slowest) - lo > 20) return <p className="mt-1 text-[12px] text-fg">It is {(mean(slowest) / Math.max(lo, 0.001)).toFixed(0)} times slower on {slowest.label} with the same plan: that process, not the statement, is the difference (its cache, its disk, what else it ran).</p>
        return null
      })()}
    </div>
  )
}

const STMT_SORTS = [['millis', 'Total time'], ['ops', 'Executions'], ['maxMs', 'Slowest'], ['docsExamined', 'Documents examined'], ['bytesRead', 'Read from disk'], ['writeConflicts', 'Write conflicts']]

function StatementsTab({ ws, win, focus, onReopen }) {
  const [data, setData] = useState(null)
  const [err, setErr] = useState(null)
  const [who, setWho] = useState('all')
  const [sort, setSort] = useState('millis')
  const [open, setOpen] = useState(null)
  const [internal, setInternal] = useState(false)
  const [prof, setProf] = useState(null)
  const [mode, setMode] = useState('log')
  const [slowms, setSlowms] = useState(20)
  const [secs, setSecs] = useState(120)
  const [busy, setBusy] = useState(false)
  const [tick, setTick] = useState(0)
  const live = ws.source === 'stack'
  const load = useCallback(() => mdApi.statements(ws.id, win).then((d) => { setData(d); setErr(null) }).catch((e) => setErr(e.message)), [ws.id, win])
  useEffect(() => { load() }, [load])
  useEffect(() => { if (live) mdApi.profiling(ws.id).then(setProf).catch(() => {}) }, [ws.id, live, tick])
  const running = (data?.captures || []).find((c) => c.state === 'running')
  // While a recording runs, watch for its end: the shared hook stops asking when the page
  // is not on screen.
  usePolling(() => { load(); setTick((t) => t + 1) }, 3000, { enabled: !!running })
  const nodes = (data?.nodes || []).filter((n) => n.source)
  // Start on the process chosen on the timeline when it has statements.
  const started = useRef(false)
  useEffect(() => {
    if (started.current || !nodes.length) return
    started.current = true
    if (nodes.some((n) => n.key === focus[0])) setWho(focus[0])
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [nodes.length])
  const chosen = who === 'all' ? nodes : nodes.filter((n) => n.key === who)
  const shapes = useMemo(() => mergeShapes(chosen).filter((s) => internal || !s.internal).sort((a, b) => (b[sort] || 0) - (a[sort] || 0)), [chosen, sort, internal])
  const total = shapes.reduce((a, s) => a + (s.millis || 0), 0) || 1
  const targets = ws.nodes.filter((n) => n.nodeId && (focus.includes(n.key)))
  const start = async () => {
    setBusy(true); setErr(null)
    try { await mdApi.capture(ws.id, { nodes: targets.map((n) => n.key), mode, slowms: Number(slowms), sampleRate: 1, seconds: Number(secs) }); await load() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const last = (data?.captures || [])[0]
  return (
    <div className="space-y-4">
      {err && <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err}</div>}
      {live && (
        <Card title="Record statements for a while" subtitle="Lowers the slow-operation threshold, or switches the profiler on, for a set time, then puts every setting back">
          {running ? (
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <span className="inline-flex items-center gap-2 text-fg"><span className="inline-block h-2 w-2 animate-pulse rounded-full bg-danger" /> Recording on {running.nodes.length} node{running.nodes.length === 1 ? '' : 's'} ({running.mode === 'log' ? `log at ${running.slowms} ms` : `profiler at ${running.slowms} ms`}); ends {clock(running.ends)}</span>
              <Button size="sm" variant="outline" onClick={() => mdApi.captureStop(ws.id).then(load)}>Stop now and restore</Button>
            </div>
          ) : (
            <div className="flex flex-wrap items-end gap-3 text-xs">
              <label className="flex flex-col gap-1 text-muted">How
                <select className={`${inputCls} px-2 py-1.5 text-sm`} value={mode} onChange={(e) => setMode(e.target.value)}>
                  <option value="log">Into the log (nothing written to the database)</option>
                  <option value="collection">Profiler, level 1 (system.profile)</option>
                </select>
              </label>
              <label className="flex flex-col gap-1 text-muted">Slower than, ms
                <input type="number" min="1" className={`${inputCls} w-24 px-2 py-1.5 text-sm`} value={slowms} onChange={(e) => setSlowms(e.target.value)} />
              </label>
              <label className="flex flex-col gap-1 text-muted">For
                <select className={`${inputCls} px-2 py-1.5 text-sm`} value={secs} onChange={(e) => setSecs(e.target.value)}>
                  {[[60, '1 minute'], [120, '2 minutes'], [300, '5 minutes'], [900, '15 minutes']].map(([v, w]) => <option key={v} value={v}>{w}</option>)}
                </select>
              </label>
              <Button size="sm" disabled={busy || targets.length === 0} why="Choose a running node on the timeline" onClick={start}>Record on {targets.map((n) => n.label).join(', ') || '…'}</Button>
              <Button size="sm" variant="outline" disabled={busy} onClick={async () => { setBusy(true); try { await mdApi.profileRead(ws.id, []); await load(); setTick((t) => t + 1) } catch (e) { setErr(e.message) } finally { setBusy(false) } }}>Read what the profiler already holds</Button>
              <span className="basis-full text-muted">The node is the one chosen on the timeline ({navigator.platform.includes('Mac') ? '⌘' : 'Ctrl'}-click adds more). A statement's cost on a sharded cluster is split between the router and the shards: record on both.</span>
            </div>
          )}
          {last && last.state !== 'running' && (
            <p className={`mt-3 text-xs ${last.state === 'failed' ? 'text-danger' : 'text-muted'}`}>
              Last recording: {clock(last.started)} to {clock(last.ends)}, {last.mode === 'log' ? 'into the log' : `profiler, ${last.docs || 0} documents read`}. {last.state === 'restored' ? 'Every setting was put back.' : last.note}
              {last.mode === 'log' && last.state === 'restored' && <> The lines are in the nodes' logs now: <button type="button" className="text-primary underline" onClick={onReopen}>read the nodes again</button> to see them here.</>}
            </p>
          )}
          {prof && (
            <div className="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-muted">
              {prof.map((p) => (
                <span key={p.key}>{p.label}: {p.err ? <span className="text-danger">{p.err}</span> : (p.dbs || []).length === 0 ? 'no user database' : p.dbs.map((d) => `${p.router ? 'log' : d.db} ${d.was > 0 ? `profiler level ${d.was}, ` : ''}${d.slowms} ms${d.held ? `, ${d.held.toLocaleString()} kept since ${clock(d.oldest)}` : ''}`).join(' · ')}</span>
              ))}
            </div>
          )}
        </Card>
      )}
      {!data && <div className="h-32 animate-pulse rounded-xl bg-surface2/60" />}
      {data && nodes.length === 0 && (
        <p className="rounded-xl border border-dashed px-4 py-8 text-center text-sm leading-relaxed text-muted">
          No statement was recorded in this window. The log only holds operations slower than the threshold (100 ms unless changed), and the profiler is off unless switched on.
          {live ? ' Record for a few minutes above, or read what the profiler holds.' : ' Upload a log with slow-operation lines, or an export of system.profile, beside the diagnostic data.'}
        </p>
      )}
      {nodes.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-2 text-xs">
            <button type="button" onClick={() => setWho('all')} className={`rounded-full px-2.5 py-1 ${who === 'all' ? 'bg-primary text-primary-fg' : 'bg-surface2 text-fg'}`}>All {nodes.length} with statements</button>
            {nodes.map((n) => <button key={n.key} type="button" onClick={() => setWho(n.key)} className={`rounded-full px-2.5 py-1 ${who === n.key ? 'bg-primary text-primary-fg' : 'bg-surface2 text-fg'}`}>{n.label} <span className="opacity-70">{n.stats.ops.toLocaleString()}</span></button>)}
            <label className="ml-auto flex items-center gap-1.5 text-muted"><input type="checkbox" checked={internal} onChange={(e) => setInternal(e.target.checked)} /> the server's own operations too</label>
            <select className={`${inputCls} px-2 py-1 text-xs`} value={sort} onChange={(e) => setSort(e.target.value)}>{STMT_SORTS.map(([k, w]) => <option key={k} value={k}>By {w.toLowerCase()}</option>)}</select>
          </div>
          <Card>
            <div className="space-y-1.5 text-[13px] leading-relaxed">
              {chosen.length > 3 && (() => {
                const sum = (f) => chosen.reduce((a, n) => a + f(n), 0)
                const rec = sum((n) => n.stats.ops)
                const all = sum((n) => n.coverage?.ops || 0)
                const ms = sum((n) => n.stats.millis)
                const allMs = sum((n) => n.coverage?.millis || 0)
                return <p><span className="font-medium text-fg">{chosen.length} processes:</span> <span className="text-fg">{rec.toLocaleString()} operations recorded{all > 0 ? `, of ${num(all)} the metrics counted: ${(100 * rec / all).toFixed(rec / all < 0.01 ? 2 : 1)}% of the operations and ${Math.min(100, 100 * ms / Math.max(1, allMs)).toFixed(0)}% of their time` : ''}.</span> <span className="text-muted">Choose a process above for its own figures.</span></p>
              })()}
              {chosen.length <= 3 && chosen.map((n) => (
                <p key={n.key}><span className="font-medium text-fg">{n.label}</span> <span className="text-muted">from its {n.source === 'profiler' ? 'profiler documents' : "log's slow-operation lines"}: </span>
                  <span className="text-fg">{n.coverage ? n.coverage.sentence : `${n.stats.ops.toLocaleString()} operations recorded; no metrics for this span to set them against.`}</span>
                  {n.otherOps > 0 && <span className="text-muted"> The {n.source === 'profiler' ? 'log' : 'profiler'} holds {n.otherOps.toLocaleString()} for the same span and was not added: they are the same operations.</span>}</p>
              ))}
              <p className="text-xs text-muted">Statements faster than the threshold are not in the record at all. Rank is by cost, not by how slow one execution was.</p>
            </div>
          </Card>
          <div className="overflow-hidden rounded-xl border bg-surface">
            <table className="w-full text-[12px]">
              <thead className="text-left text-[11px] text-muted"><tr>
                <th className="px-3 py-2">Statement shape</th><th className="px-2 py-2 text-right">Runs</th><th className="px-2 py-2 text-right">Total</th><th className="px-2 py-2 text-right">Mean</th><th className="px-2 py-2 text-right">Slowest</th>
                <th className="px-2 py-2 text-right">Examined / returned</th><th className="px-2 py-2">Plan</th>
              </tr></thead>
              <tbody>
                {shapes.slice(0, 200).map((s) => {
                  const ratio = s.returned > 0 ? s.docsExamined / s.returned : s.docsExamined
                  const flags = [s.collscans > 0 && 'scans the collection', s.inMemSorts > 0 && 'sorts in memory', s.spilled > 0 && 'spills to disk', s.writeConflicts > 0 && `${s.writeConflicts.toLocaleString()} conflicts`,
                    s.time && s.time.writeConcern > 0.5 * s.time.total && 'waits for the write concern',
                    s.time && s.time.disk > 0.5 * s.time.total && 'waits on disk reads',
                    s.time && s.time.queued > 0.5 * s.time.total && 'queued for admission',
                    (s.planSpans || []).filter((p) => p.plan !== 'EOF').length > 1 && `${s.planSpans.filter((p) => p.plan !== 'EOF').length} plans`,
                    !(s.time && (s.time.writeConcern > 0.5 * s.time.total || s.time.queued > 0.5 * s.time.total)) && s.waitedMs > 0.5 * s.millis && s.millis > 0 && 'mostly waiting'].filter(Boolean)
                  return (
                    <FragmentRow key={s.key} s={s} source={nodeSource(ws.nodes.find((n) => n.key === s.sampleKey))} win={{ from: data.nodes?.[0]?.from || win?.from || ws.from, to: data.nodes?.[0]?.to || win?.to || ws.to }} ratio={ratio} flags={flags} share={(s.millis || 0) / total} open={open === s.key} onToggle={() => setOpen(open === s.key ? null : s.key)} />
                  )
                })}
              </tbody>
            </table>
            {shapes.length > 200 && <p className="px-3 py-2 text-xs text-muted">{shapes.length - 200} more shapes below these.</p>}
          </div>
        </>
      )}
    </div>
  )
}

// maskValues replaces every value in a JSON sample with ?, keeping its keys and operators:
// the statement can be shown to someone without the data in it.
function maskValues(text) {
  const ext = /^\$(oid|date|numberLong|numberDecimal|numberInt|numberDouble|binary|uuid|timestamp|regularExpression)$/
  const walk = (v) => {
    if (Array.isArray(v)) return v.map(walk)
    if (v && typeof v === 'object') {
      const ks = Object.keys(v)
      if (ks.length === 1 && ext.test(ks[0])) return '?'
      return Object.fromEntries(ks.map((k) => [k, walk(v[k])]))
    }
    return '?'
  }
  try {
    const doc = JSON.parse(text)
    // The command's own first field names the collection, which is not data.
    const [first] = Object.keys(doc)
    const out = walk(doc)
    if (first && typeof doc[first] === 'string') out[first] = doc[first]
    return JSON.stringify(out)
  } catch {
    // A sample cut short is not JSON: strings and numbers by pattern.
    // Every string is taken left to right; one followed by a colon is a key and stays.
    return text.replace(/"(?:[^"\\]|\\.)*"/g, (m, off, all) => (/^\s*:/.test(all.slice(off + m.length)) ? m : '"?"')).replace(/:\s*-?\d+(\.\d+)?/g, ': ?')
  }
}

export function SampleBox({ text, open }) {
  const [masked, setMasked] = useState(() => { try { return localStorage.getItem('dbcanvas.mongodiag.mask') === '1' } catch { return false } })
  const shown = masked ? maskValues(text) : text
  const toggle = () => { const v = !masked; setMasked(v); try { localStorage.setItem('dbcanvas.mongodiag.mask', v ? '1' : '0') } catch { /* private mode */ } }
  return (
    <div className="mt-2">
      <div className="mb-1 flex items-center gap-2 text-[11px] text-muted">
        <span>The slowest run, as recorded</span>
        {open && <OpenInExplorer {...open} engine="mongodb" text={text} />}
        <label className="ml-auto flex items-center gap-1"><input type="checkbox" checked={masked} onChange={toggle} /> hide the values (to share it)</label>
        <CopyBtn text={shown} size={12} />
      </div>
      <pre className="max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-lg border bg-surface p-2 font-mono text-[11px] text-fg">{shown}</pre>
    </div>
  )
}

function FragmentRow({ s, source, ratio, flags, share, open, onToggle, win }) {
  return (
    <>
      <tr className="cursor-pointer border-t align-top hover:bg-surface2" onClick={onToggle}>
        <td className="px-3 py-2">
          <div className="text-fg"><span className="font-medium">{s.op}</span> <span className="text-muted">{s.ns}</span></div>
          <div className="mt-0.5 break-all font-mono text-[11px] text-muted">{(s.shape || '').slice(0, open ? 2000 : 150)}</div>
          {flags.length > 0 && <div className="mt-1 flex flex-wrap gap-1">{flags.map((f) => <span key={f} className="rounded bg-warning/15 px-1.5 py-0.5 text-[10.5px] text-warning">{f}</span>)}</div>}
          <div className="mt-1 h-1 rounded bg-surface2"><div className="h-1 rounded bg-primary" style={{ width: `${Math.max(1, share * 100)}%` }} /></div>
        </td>
        <td className="px-2 py-2 text-right font-mono text-fg">{s.ops.toLocaleString()}</td>
        <td className="px-2 py-2 text-right font-mono text-fg">{num(s.millis, 'ms')}<div className="text-muted">{(share * 100).toFixed(share < 0.1 ? 1 : 0)}%</div></td>
        <td className="px-2 py-2 text-right font-mono text-muted">{num(s.millis / Math.max(1, s.ops), 'ms')}</td>
        <td className="px-2 py-2 text-right font-mono text-muted">{num(s.maxMs, 'ms')}</td>
        <td className={`px-2 py-2 text-right font-mono ${ratio >= 100 ? 'text-danger' : 'text-muted'}`}>{s.docsExamined ? `${num(s.docsExamined)} / ${num(s.returned)}` : '—'}{ratio >= 10 && <div>{num(ratio)} : 1</div>}</td>
        <td className="px-2 py-2 text-muted">{(s.plans || []).slice(0, 2).map((p) => <div key={p.name} className="max-w-[220px] truncate font-mono text-[11px]" title={p.name}>{p.name}</div>)}{(s.plans || []).length > 1 && <div className="text-warning">{s.plans.length} plans</div>}</td>
      </tr>
      {open && (
        <tr className="border-t bg-bg/50"><td colSpan={7} className="px-3 py-3">
          <div className="grid gap-x-6 gap-y-1 text-[12px] md:grid-cols-3">
            <div><span className="text-muted">Seen</span> <span className="font-mono text-fg">{clock(s.firstTs)} – {clock(s.lastTs)}</span></div>
            <div><span className="text-muted">Keys examined</span> <span className="font-mono text-fg">{num(s.keysExamined)}</span></div>
            <div><span className="text-muted">Read from disk</span> <span className="font-mono text-fg">{num(s.bytesRead, 'bytes')} in {num(s.timeReadingMicros, 'µs')}</span></div>
            <div><span className="text-muted">On CPU</span> <span className="font-mono text-fg">{s.cpuOps ? num(s.cpuNanos / 1000, 'µs') : 'not reported'}</span></div>
            {!s.time && <div><span className="text-muted">Not working (queued, locked, waiting)</span> <span className="font-mono text-fg">{num(s.waitedMs, 'ms')}</span></div>}
            <div><span className="text-muted">Where</span> <span className="text-fg">{(s.where || []).join(', ')}{s.app ? ` · from ${s.app}` : ''}</span></div>
          </div>
          {(s.plans || []).length > 0 && <div className="mt-2 text-[12px]"><span className="text-muted">Plans: </span>{s.plans.map((p) => <span key={p.name} className="mr-3 font-mono text-fg">{p.name} <span className="text-muted">×{p.ops.toLocaleString()}</span></span>)}</div>}
          {s.index && (
            <div className="mt-2 rounded-lg border border-warning/40 bg-warning/10 px-2.5 py-1.5 text-[12px] text-fg">
              It scans the collection and no index served its filter. One on <span className="font-mono">{s.index}</span> would let it read only what matches (fields matched exactly first, then the sort, then ranges).{s.indexNote ? ` ${s.indexNote}` : ' Look at the collection\'s indexes first: one that begins with the same fields may only need extending.'}
            </div>
          )}
          <TimeSplit t={s.time} />
          <RunsChart s={s} from={win.from} to={win.to} />
          <PlanHistory s={s} />
          <MembersOfShape s={s} />
          {s.sample && <SampleBox text={s.sample} open={{ ...source, op: s.op, ns: s.ns, title: `${s.op} ${s.ns}` }} />}
        </td></tr>
      )}
    </>
  )
}

// ------------------------------------------------------------------------------ cluster

// SpellBar is a member's states across the window, as one thin bar.
function SpellBar({ spells, from, to, gaps = [] }) {
  if (!(to > from)) return null
  const W = 100
  return (
    <svg viewBox={`0 0 ${W} 6`} preserveAspectRatio="none" className="h-2 w-full rounded-sm bg-surface2">
      {(spells || []).map((sp, i) => {
        const a = Math.max(sp.from, from)
        const b = Math.min(sp.to, to)
        if (b <= a) return null
        return <rect key={i} x={((a - from) / (to - from)) * W} width={Math.max(0.3, ((b - a) / (to - from)) * W)} y="0" height="6" fill={STATE_COLOR[sp.name] || '#868E96'}><title>{`${sp.name.toLowerCase()} ${clock(a)} – ${clock(b)}`}</title></rect>
      })}
      {gaps.map(([ga, gb], i) => {
        const a = Math.max(ga, from)
        const b = Math.min(gb, to)
        if (b <= a) return null
        return <rect key={`g${i}`} x={((a - from) / (to - from)) * W} width={Math.max(0.3, ((b - a) / (to - from)) * W)} y="0" height="6" fill="var(--bg)"><title>{`no samples ${clock(a)} – ${clock(b)}`}</title></rect>
      })}
    </svg>
  )
}

function linkCell(l) {
  if (!l) return { text: '—', tone: 'text-muted', title: 'not seen from here' }
  const parts = []
  if (l.ping != null) parts.push(l.ping < 1 ? '<1 ms' : `${l.ping < 10 ? l.ping.toFixed(1) : Math.round(l.ping)} ms`)
  const title = `${l.from} → ${l.to}: median round trip ${l.ping == null ? 'not measured' : `${l.ping.toFixed(2)} ms`}, highest ${l.pingMax == null ? '—' : `${Math.round(l.pingMax)} ms`}${l.down > 0 ? `, unreachable for ${dur(l.down)}` : ''}${(l.states || []).length ? `; seen as ${l.states.map((x) => x.toLowerCase()).join(', ')}` : ''}`
  if (l.down >= 1) return { text: `down ${dur(l.down)}`, sub: parts[0], tone: 'text-danger bg-danger/10', title }
  const slow = (l.ping != null && l.ping >= 20) || l.slow >= 10
  if (l.slow >= 10) return { text: `slow ${dur(l.slow)}`, sub: `up to ${Math.round(l.pingMax)} ms, median ${parts[0]}`, tone: 'text-warning bg-warning/10', title: title + `; 50 ms or more for ${dur(l.slow)}` }
  const sub = l.pingMax != null && l.pingMax >= 20 && l.pingMax >= 5 * Math.max(1, l.ping || 0) ? `max ${Math.round(l.pingMax)} ms` : ''
  return { text: parts[0] || '—', sub, tone: slow ? 'text-warning bg-warning/10' : 'text-fg', title: title + (l.slow > 0 ? `; 50 ms or more for ${dur(l.slow)}` : '') }
}

// ClusterMap is the topology as the captures saw it over the window: routers, then each
// replica set with its members' states, then how each member reached the others.
function ClusterMap({ ws, win, onFocus, reading }) {
  const [links, setLinks] = useState(null)
  const [err, setErr] = useState(null)
  const from = win?.from || ws.from
  const to = win?.to || ws.to
  useEffect(() => {
    let live = true
    setLinks(null)
    mdApi.links(ws.id, win).then((l) => live && setLinks(l)).catch((e) => live && setErr(e.message))
    return () => { live = false }
  }, [ws.id, win])
  const routers = ws.nodes.filter((n) => n.kind === 'mongos')
  const sets = useMemo(() => {
    const by = {}
    for (const n of ws.nodes) {
      if (!n.replSet || !n.anatomy) continue
      const s = (by[n.replSet] ||= { name: n.replSet, role: n.role || '', members: {}, own: {} })
      s.own[n.anatomy.members?.find((m) => m.self)?.name || n.label] = n
      for (const m of n.anatomy.members || []) {
        const name = m.name || `member ${m.id}`
        // A member's own view of itself is the best; otherwise the first that saw it.
        if (m.self || !s.members[name]) s.members[name] = { name, spells: m.spells || [], self: m.self }
      }
    }
    const order = (s) => (/config/.test(s.role) ? 0 : /shard/.test(s.role) ? 1 : 2)
    return Object.values(by).sort((a, b) => order(a) - order(b) || a.name.localeCompare(b.name))
  }, [ws])
  if (sets.length === 0 && routers.length === 0) return null
  const elections = (set) => (reading?.findings || []).filter((f) => f.rule === 'election' && f.subject === set && / elected primary/.test(f.title)).length
  return (
    <Card title="The cluster as the captures saw it" subtitle={`${clock(from)} – ${clock(to)} · each member's states across the window, and the heartbeat round trip from each member that has a capture to every other`}>
      {routers.length > 0 && (
        <div className="mb-3 flex flex-wrap items-center gap-2 text-[12px]">
          <span className="text-muted">Routers</span>
          {routers.map((r) => <button key={r.key} type="button" onClick={() => onFocus(r.key, false)} className="rounded-md border px-2 py-1 font-medium text-fg hover:bg-surface2" style={{ borderColor: '#22B8CF' }}>{r.label}</button>)}
          <span className="text-muted">→ {sets.filter((s) => /shard/.test(s.role)).length} shards</span>
        </div>
      )}
      {err && <p className="text-xs text-danger">{err}</p>}
      <div className="grid gap-3 lg:grid-cols-2 2xl:grid-cols-3">
        {sets.map((s) => {
          const sl = (links || []).find((x) => x.set === s.name)
          const members = Object.values(s.members).sort((a, b) => a.name.localeCompare(b.name))
          const names = members.map((m) => m.name)
          const observers = sl?.observers || []
          const n = elections(s.name)
          return (
            <div key={s.name} className="rounded-lg border bg-bg/40 p-3">
              <div className="mb-2 flex items-baseline gap-2">
                <span className="font-semibold text-fg">{s.name}</span>
                <span className="text-[11px] text-muted">{/config/.test(s.role) ? 'config servers' : /shard/.test(s.role) ? 'shard' : 'replica set'}</span>
                {n > 0 && <span className="ml-auto rounded bg-warning/15 px-1.5 py-0.5 text-[10.5px] text-warning">{n} election{n === 1 ? '' : 's'}</span>}
              </div>
              <div className="space-y-1">
                {members.map((m) => {
                  const own = s.own[m.name]
                  return (
                    <div key={m.name} className="grid grid-cols-[88px_minmax(0,1fr)] items-center gap-2 text-[12px]">
                      <button type="button" disabled={!own} onClick={() => own && onFocus(own.key, false)} className={`truncate text-left ${own ? 'text-fg hover:underline' : 'text-muted'}`} title={own ? `${m.name}: host #${own.hostGroup + 1}` : `${m.name}: no capture of its own`}>{m.name}</button>
                      <SpellBar spells={own?.anatomy?.spells?.length ? own.anatomy.spells : m.spells} gaps={own?.anatomy?.gaps || []} from={from} to={to} />
                    </div>
                  )
                })}
              </div>
              {observers.length > 0 && (
                <table className="mt-3 w-full table-fixed text-[11.5px]">
                  <thead><tr><th className="w-[88px] text-left text-[10.5px] font-normal text-muted">seen from ↓ to →</th>{names.map((nm) => <th key={nm} className="truncate px-1 text-center text-[10.5px] font-medium text-muted">{nm}</th>)}</tr></thead>
                  <tbody>
                    {observers.map((o) => (
                      <tr key={o}>
                        <td className="truncate py-0.5 text-muted">{o}</td>
                        {names.map((nm) => {
                          if (nm === o) return <td key={nm} className="px-1 text-center text-muted/50">·</td>
                          const c = linkCell(sl.links.find((l) => l.from === o && l.to === nm))
                          return <td key={nm} title={c.title} className={`rounded px-1 py-0.5 text-center font-mono ${c.tone}`}>{c.text}{c.sub && <div className="text-[10px] opacity-75">{c.sub}</div>}</td>
                        })}
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
              {!links && <div className="mt-3 h-10 animate-pulse rounded bg-surface2/60" />}
              {sl && (() => {
                // A member everyone found slow is the member; one watcher who found everyone slow is the watcher.
                const bad = (l) => (l.ping ?? 0) >= 20 || l.slow >= 10 || l.down >= 1
                const slowTo = names.filter((nm) => { const ls = sl.links.filter((l) => l.to === nm); return ls.length >= 2 && ls.every(bad) })
                const slowFrom = observers.filter((o) => { const ls = sl.links.filter((l) => l.from === o); return ls.length >= 2 && ls.every(bad) })
                if (slowTo.length === 1 && (slowFrom.length === 0 || (slowFrom.length === 1 && slowFrom[0] === slowTo[0]))) return <p className="mt-2 text-[12px] text-fg">Every member saw {slowTo[0]} slow or unreachable{slowFrom[0] === slowTo[0] ? `, and ${slowTo[0]} saw them so too` : ''}, while the others reached one another normally: the trouble is {slowTo[0]} or its network, not the members watching it.</p>
                if (slowFrom.length === 1 && slowTo.length === 0) return <p className="mt-2 text-[12px] text-fg">{slowFrom[0]} saw every other member slow or unreachable, and they did not see one another so: the trouble is on {slowFrom[0]}'s side.</p>
                return null
              })()}
            </div>
          )
        })}
      </div>
      <div className="mt-2 flex flex-wrap gap-x-3 gap-y-0.5 text-[10.5px] text-muted">
        {['PRIMARY', 'SECONDARY', 'STARTUP2', 'ROLLBACK', 'DOWN'].map((x) => <span key={x} className="inline-flex items-center gap-1"><span className="inline-block h-2 w-3 rounded-sm" style={{ background: STATE_COLOR[x] }} />{x === 'STARTUP2' ? 'starting / recovering' : x.toLowerCase()}</span>)}
        <span>gap: no samples · cells: median round trip of the window, the highest when it was far above it, or the time it was unreachable</span>
      </div>
    </Card>
  )
}

function ClusterTab({ ws, reading, onFocus, win }) {
  const [params, setParams] = useState({})
  const withData = ws.nodes.filter((n) => n.capture)
  useEffect(() => {
    let live = true
    Promise.all(withData.slice(0, 24).map((n) => mdApi.params(ws.id, n.key).then((p) => [n.key, p]).catch(() => [n.key, null])))
      .then((all) => live && setParams(Object.fromEntries(all)))
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ws.id])
  // Settings that are not the same on every process of the same kind.
  const drift = useMemo(() => {
    const by = {}
    for (const n of withData) {
      const p = params[n.key]
      if (!p) continue
      const kind = n.kind === 'mongos' ? 'mongos' : 'mongod'
      for (const row of p.params || []) {
        if (/^(featureCompatibilityVersion|.*Time$)/.test(row.name)) continue
        ;((by[kind] ||= {})[row.name] ||= {})[n.label] = row.value
      }
      for (const [k, v] of Object.entries(p.header || {})) {
        if (['host', 'port', 'process', 'memNote', 'dbPath', 'logPath', 'replSet', 'clusterRole'].includes(k)) continue
        ;((by[kind] ||= {})[`header: ${k}`] ||= {})[n.label] = v
      }
    }
    const out = []
    for (const [kind, names] of Object.entries(by)) {
      for (const [name, vals] of Object.entries(names)) {
        const distinct = new Set(Object.values(vals))
        if (distinct.size > 1 && Object.keys(vals).length > 1) out.push({ kind, name, vals })
      }
    }
    return out.sort((a, b) => a.name.localeCompare(b.name))
  }, [params, withData])
  const changed = withData.flatMap((n) => (params[n.key]?.params || []).filter((r) => r.changed).map((r) => ({ ...r, node: n.label })))
  const hosts = new Set(withData.map((n) => n.hostGroup)).size
  return (
    <div className="space-y-4">
      <ClusterMap ws={ws} win={win} onFocus={onFocus} reading={reading} />
      <Card title="Processes" subtitle={`${withData.length} with diagnostic data, on ${hosts} host${hosts === 1 ? '' : 's'} (processes that share a machine are judged for its memory, CPU and disks once)`}>
        <div className="overflow-auto">
          <table className="w-full text-[12.5px]">
            <thead className="text-left text-[11px] text-muted"><tr>
              {['Process', 'Role', 'Set', 'Version', 'Host', 'Covers', 'Samples', 'Metrics', 'Cache', 'Findings'].map((h) => <th key={h} className="px-2 py-1.5 font-medium">{h}</th>)}
            </tr></thead>
            <tbody>
              {ws.nodes.map((n) => {
                const a = n.anatomy
                const r = reading?.nodes?.[n.key]
                return (
                  <tr key={n.key} className="cursor-pointer border-t hover:bg-surface2" onClick={() => onFocus(n.key, false)}>
                    <td className="px-2 py-1.5 font-medium text-fg">{n.label}{n.err && <span className="ml-2 text-danger">{n.err}</span>}</td>
                    <td className="px-2 py-1.5 text-muted">{n.role || n.kind || '—'}</td>
                    <td className="px-2 py-1.5 text-muted">{n.replSet || '—'}</td>
                    <td className="px-2 py-1.5 text-muted">{n.version || '—'}</td>
                    <td className="px-2 py-1.5 text-muted">{a ? `#${n.hostGroup + 1}${a.cores ? ` · ${a.cores} cores` : ''}${a.memMB ? ` · ${num(a.memMB, 'MiB')}` : ''}` : '—'}</td>
                    <td className="px-2 py-1.5 font-mono text-muted">{a ? `${clock(a.from)} – ${clock(a.to)}` : '—'}</td>
                    <td className="px-2 py-1.5 font-mono text-muted">{a ? a.samples.toLocaleString() : '—'}</td>
                    <td className="px-2 py-1.5 font-mono text-muted">{a ? `${a.metrics.toLocaleString()} (${a.moving.toLocaleString()} move)` : '—'}</td>
                    <td className="px-2 py-1.5 font-mono text-muted">{a?.cacheMB ? num(a.cacheMB, 'MiB') : '—'}</td>
                    <td className="px-2 py-1.5">{r ? (r.crit + r.warn === 0 ? <Badge tone="success">quiet</Badge> : <span className="flex gap-1">{r.crit > 0 && <Badge tone="danger">{r.crit}</Badge>}{r.warn > 0 && <Badge tone="warning">{r.warn}</Badge>}</span>) : '—'}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </Card>
      <Card title="Settings that differ between processes" subtitle="Parameters and header facts recorded in the diagnostic data, compared across processes of the same kind">
        {drift.length === 0 ? <p className="text-xs text-muted">{Object.keys(params).length ? 'None: every process of a kind recorded the same settings.' : 'Reading…'}</p> : (
          <div className="max-h-[360px] overflow-auto">
            <table className="w-full text-[12px]">
              <tbody>{drift.map((d) => (
                <tr key={d.kind + d.name} className="border-t align-top">
                  <td className="w-[34%] break-all px-2 py-1.5 font-mono text-fg">{d.name}</td>
                  <td className="px-2 py-1.5">{Object.entries(d.vals).map(([n, v]) => <span key={n} className="mr-3 inline-block"><span className="text-muted">{n}</span> <span className="font-mono text-fg">{String(v).slice(0, 80)}</span></span>)}</td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        )}
      </Card>
      {changed.length > 0 && (
        <Card title="Parameters that changed while the capture ran" subtitle="The time is when the server next recorded its parameters (every five minutes), not the moment of the change">
          <table className="w-full text-[12px]"><tbody>{changed.map((r, i) => (
            <tr key={i} className="border-t"><td className="px-2 py-1.5 font-mono text-muted">{clock(r.t)}</td><td className="px-2 py-1.5 text-muted">{r.node}</td><td className="px-2 py-1.5 font-mono text-fg">{r.name}</td>
              <td className="break-all px-2 py-1.5 font-mono text-muted">{String(r.prev || '(unset)').slice(0, 60)} → <span className="text-fg">{String(r.value).slice(0, 60)}</span></td></tr>
          ))}</tbody></table>
        </Card>
      )}
    </div>
  )
}

// ------------------------------------------------------------------------------ sources

// collect walks dropped files and folders, keeping each file's path: the directory is
// what says which process a file came from.
async function collect(items) {
  const out = []
  const walk = async (entry, base) => {
    if (entry.isFile) {
      await new Promise((res) => entry.file((f) => { out.push({ file: f, path: base + f.name }); res() }, res))
    } else if (entry.isDirectory) {
      const rd = entry.createReader()
      for (;;) {
        const batch = await new Promise((res) => rd.readEntries(res, () => res([])))
        if (!batch.length) break
        for (const e of batch) await walk(e, `${base}${entry.name}/`)
      }
    }
  }
  for (const it of items) {
    const e = it.webkitGetAsEntry?.()
    if (e) await walk(e, '')
    else { const f = it.getAsFile?.(); if (f) out.push({ file: f, path: f.name }) }
  }
  return out
}

// worth keeps what can be diagnostic data, a log or an archive of them. A folder dropped
// one level too high is a whole dbPath, and a 40 GB collection file is not worth uploading
// to learn that it is not a log.
const worth = (f) => {
  const name = (f.path || f.name || '').split('/').pop()
  if (/^metrics\./.test(name)) return true
  if (/\.(tgz|tar|gz|zip)(\.|$)/i.test(name)) return true
  if (/(mongod|mongos|mongo).*\.log|\.log(\.|$)/i.test(name)) return true
  return false
}

function Sources({ onOpen, busy, setBusy, setErr, refresh }) {
  const [targets, setTargets] = useState([])
  const [recent, setRecent] = useState([])
  const [stack, setStack] = useState('')
  const [picked, setPicked] = useState({})
  const [over, setOver] = useState(false)
  const fileIn = useRef(null)
  const dirIn = useRef(null)
  useEffect(() => {
    mdApi.targets().then((t) => { setTargets(t); if (t.length) setStack((s) => s || String(t[0].stackId)) }).catch(() => {})
    mdApi.list().then(setRecent).catch(() => {})
  }, [refresh])
  const stacks = useMemo(() => { const m = new Map(); for (const t of targets) if (!m.has(t.stackId)) m.set(t.stackId, t.stackName); return [...m] }, [targets])
  const inStack = targets.filter((t) => String(t.stackId) === stack)
  const chosen = inStack.filter((t) => picked[t.nodeId] !== false)
  const run = async (p) => { setBusy(true); setErr(null); try { onOpen(await p) } catch (e) { setErr(e.message) } finally { setBusy(false) } }
  const upload = (files) => {
    const keep = files.filter(worth)
    if (!keep.length) { setErr('Nothing in that looks like diagnostic.data (metrics.* files), a mongod or mongos log, or an archive of them.'); return }
    run(mdApi.upload(keep))
  }
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Card title="Read a running cluster" subtitle="Every chosen node's diagnostic data and its log, together">
        {targets.length === 0 ? <p className="text-sm text-muted">No running MongoDB node. Deploy one, or upload files.</p> : (
          <div>
            <select className={`${inputCls} w-full px-2 py-2 text-sm`} value={stack} onChange={(e) => { setStack(e.target.value); setPicked({}) }}>
              {stacks.map(([id, name]) => <option key={id} value={id}>{name}</option>)}
            </select>
            <div className="mt-2 flex max-h-44 flex-wrap gap-1.5 overflow-auto">
              {inStack.map((t) => (
                <button key={t.nodeId} type="button" onClick={() => setPicked((p) => ({ ...p, [t.nodeId]: p[t.nodeId] === false }))}
                  className={`rounded-full border px-2.5 py-1 text-xs ${picked[t.nodeId] !== false ? 'border-primary/60 bg-primary/15 text-fg' : 'text-muted'}`}>{t.label}</button>
              ))}
            </div>
            <div className="mt-3 flex items-center gap-3">
              <Button disabled={busy || chosen.length === 0} onClick={() => run(mdApi.open(Number(stack), chosen.length === inStack.length ? [] : chosen.map((t) => t.nodeId)))}>
                {busy ? 'Reading…' : `Read ${chosen.length === inStack.length ? 'all' : chosen.length} ${chosen.length === 1 ? 'node' : 'nodes'}`}
              </Button>
              <span className="text-xs text-muted">Nothing is changed on the nodes.</span>
            </div>
          </div>
        )}
      </Card>
      <Card title="Or bring files" subtitle="diagnostic.data, mongod and mongos logs, or an archive of them: one process or twenty">
        <div
          onDragOver={(e) => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)}
          onDrop={async (e) => { e.preventDefault(); setOver(false); upload(await collect([...e.dataTransfer.items])) }}
          className={`flex flex-col items-center justify-center rounded-xl border-2 border-dashed px-4 py-7 text-center ${over ? 'border-primary bg-primary/10' : 'border-border'}`}
        >
          <Icon.Upload size={22} />
          <p className="mt-2 text-sm text-fg">Drop files or folders here</p>
          <p className="mt-1 max-w-md text-xs leading-relaxed text-muted">A folder per host keeps the members apart: each one's diagnostic.data and the log beside it become one process. Nothing leaves this machine.</p>
          <div className="mt-3 flex gap-2">
            <Button size="sm" variant="outline" onClick={() => fileIn.current.click()}>Choose files</Button>
            <Button size="sm" variant="outline" onClick={() => dirIn.current.click()}>Choose a folder</Button>
          </div>
          <input ref={fileIn} type="file" multiple className="sr-only" onChange={(e) => upload([...e.target.files].map((f) => ({ file: f, path: f.name })))} />
          <input ref={dirIn} type="file" multiple className="sr-only" webkitdirectory="" directory="" onChange={(e) => upload([...e.target.files].map((f) => ({ file: f, path: f.webkitRelativePath || f.name })))} />
        </div>
      </Card>
      {recent.length > 0 && (
        <Card title="Read before" className="lg:col-span-2">
          <div className="flex flex-wrap gap-2">
            {recent.slice(0, 12).map((r) => (
              <button key={r.id} type="button" className="rounded-lg border px-3 py-2 text-left text-xs hover:bg-surface2" onClick={() => run(mdApi.get(r.id))}>
                <span className="block font-medium text-fg">{r.label}</span>
                <span className="text-muted">{r.nodes} process{r.nodes === 1 ? '' : 'es'} · {stamp(r.from)} · {dur(r.to - r.from)}</span>
              </button>
            ))}
          </div>
        </Card>
      )}
    </div>
  )
}

// --------------------------------------------------------------------------------- page

const TABS = [['account', 'What happened'], ['charts', 'Charts'], ['explore', 'Every metric'], ['logs', 'Logs'], ['statements', 'Statements'], ['cluster', 'Cluster and settings']]

// The view the address asks for: #diagnose/ftdc/<workspace>?from=&to=&tab=&focus=a,b
function readView() {
  const [path, q = ''] = location.hash.replace(/^#/, '').split('?')
  const parts = path.split('/')
  if (parts[0] !== 'diagnose' || parts[1] !== 'ftdc' || !parts[2]) return null
  const p = new URLSearchParams(q)
  return { id: parts[2], from: Number(p.get('from')) || 0, to: Number(p.get('to')) || 0, tab: p.get('tab') || '', focus: (p.get('focus') || '').split(',').filter(Boolean) }
}
// Diagnose keeps every tool mounted; only the one in the address is on screen.
const onThisPage = () => /^#diagnose\/ftdc(\/|\?|$)/.test(location.hash)

// mdReport is the reading as a document to paste into a case or a ticket: what was read,
// the account, every finding with what it means, what to do, its statement and what it
// led to, and the marks. Times as the page shows them, with the zone said.
function mdReport(ws, reading, win) {
  const L = []
  const tz = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone } catch { return '' } })()
  const from = win?.from ?? ws.from
  const to = win?.to ?? ws.to
  L.push(`# MongoDB Diagnosis: ${ws.label}`, '')
  L.push(`Window ${stamp(from)} to ${stamp(to)} (${dur(to - from)})${tz ? `, times in ${tz}` : ''}. ${ws.nodes.length} processes: ${ws.nodes.map((n) => `${n.label}${n.version ? ` ${n.version}` : ''}`).join(', ')}.`, '')
  L.push('## What happened', '')
  for (const s of reading.account) L.push(s, '')
  const byId = Object.fromEntries(reading.findings.map((f) => [f.id, f]))
  const roots = reading.findings.filter((f) => !f.cause || !byId[f.cause])
  const lvl = { crit: 'Critical', warn: 'Warning', info: 'Note' }
  const one = (f, depth) => {
    const ind = '  '.repeat(depth)
    L.push(`${ind}- **${lvl[f.worst || f.level] || f.level}** · ${f.node}${f.witnesses?.length ? ` (also ${f.witnesses.join(', ')})` : ''} · ${fill(f.title)}`)
    if (f.detail) L.push(`${ind}  ${fill(f.detail)}`)
    if (f.statement?.sentence) L.push(`${ind}  Statement: ${fill(f.statement.sentence)}${f.statement.index ? ` Index: \`${f.statement.index}\` on ${f.statement.ns}.` : ''}${f.statement.indexNote ? ` ${f.statement.indexNote}` : ''}`)
    if (f.action) L.push(`${ind}  What to do: ${fill(f.action)}`)
    for (const id of f.explains || []) if (byId[id]) one(byId[id], depth + 1)
  }
  const raised = roots.filter((f) => (f.worst || f.level) !== 'info')
  const notes = roots.filter((f) => (f.worst || f.level) === 'info')
  if (raised.length) { L.push('## Findings', ''); raised.forEach((f) => one(f, 0)); L.push('') }
  if (notes.length) { L.push('## Notes', ''); notes.forEach((f) => one(f, 0)); L.push('') }
  const marks = (ws.marks || []).filter((m) => m.to >= from && m.from <= to)
  if (marks.length) {
    L.push('## Marks', '')
    for (const m of marks) L.push(`- ${clock(m.from)} – ${clock(m.to)}${m.focus?.length ? ` (${m.focus.join(', ')})` : ''}: ${m.text.replace(/\n+/g, ' ')}`)
    L.push('')
  }
  return L.join('\n')
}

function ReportButton({ ws, reading, win }) {
  const [done, setDone] = useState('')
  if (!reading) return null
  const copy = async () => {
    try { await navigator.clipboard.writeText(mdReport(ws, reading, win)); setDone('Copied') } catch { setDone('No clipboard') }
    setTimeout(() => setDone(''), 1600)
  }
  const save = () => {
    const blob = new Blob([mdReport(ws, reading, win)], { type: 'text/markdown' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = `mongodb-diagnosis-${ws.label.replace(/[^A-Za-z0-9._-]+/g, '-')}.md`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 2000)
  }
  return (
    <span className="inline-flex items-center">
      <Button size="sm" variant="ghost" onClick={copy}>{done ? <Icon.Check size={13} /> : <Icon.Copy size={13} />} {done || 'Copy as a report'}</Button>
      <Hint text="Download the report as a Markdown file"><button type="button" onClick={save} className="rounded px-1 py-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.File size={13} /></button></Hint>
    </span>
  )
}

function CopyLink() {
  const [done, setDone] = useState(false)
  return (
    <Button size="sm" variant="ghost" onClick={async () => { try { await navigator.clipboard.writeText(location.href) } catch { /* no clipboard */ } setDone(true); setTimeout(() => setDone(false), 1500) }}>
      {done ? <Icon.Check size={13} /> : <Icon.Link size={13} />} {done ? 'Copied' : 'Copy link to this view'}
    </Button>
  )
}

export default function MongoDiag() {
  const [ws, setWs] = useState(null)
  const [raw, setRaw] = useState(null)
  const tz = useTimeZone()
  // The server writes times into its sentences as tokens; they are filled here, in the
  // zone the reader has chosen, so the text and the axes show one clock.
  const reading = useMemo(() => raw && ({
    ...raw, account: raw.account.map(fill),
    findings: raw.findings.map((f) => ({ ...f, title: fill(f.title), detail: fill(f.detail), action: fill(f.action) })),
    events: raw.events.map((e) => ({ ...e, title: fill(e.title), detail: fill(e.detail) })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }), [raw, tz])
  const [win, setWinState] = useState(null)
  const [stack, setStack] = useState([])
  const [focus, setFocus] = useState([])
  const [tab, setTab] = useState('account')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState(null)
  const [explainReq, setExplainReq] = useState(null)
  const [compact, setCompact] = useState(null)
  // Whether the timeline has been scrolled to the top of the page and is being carried
  // along: a mark just above it leaves the screen when it is.
  const topMark = useRef(null)
  const [stuck, setStuck] = useState(false)
  // The page's refresh re-reads what can be opened: nodes come and go with their stacks.
  const [refresh, setRefresh] = useState(0)
  useLiveRefresh(() => setRefresh((k) => k + 1), !ws)
  const bus = useMemo(() => createBus(), [])
  const wsId = ws?.id
  useEffect(() => {
    const el = topMark.current
    if (!el || typeof IntersectionObserver === 'undefined') return undefined
    const io = new IntersectionObserver(([e]) => setStuck(!e.isIntersecting))
    io.observe(el)
    return () => { io.disconnect(); setStuck(false) }
  }, [wsId])

  // A view asked for by the address, applied once its workspace is open.
  const pending = useRef(null)
  // A process chosen by the address is not replaced by the one with the most to say.
  const keptFocus = useRef(false)
  // Coming back to the page can write its address without the view: written again.
  const [hashTick, setHashTick] = useState(0)
  const open = useCallback((w) => {
    setWs(w); setRaw(null); setWinState(null); setStack([]); setTab('account'); setExplainReq(null)
    keptFocus.current = false
    const first = w.nodes.find((n) => n.capture)
    setFocus(first ? [first.key] : [])
    const v = pending.current
    pending.current = null
    if (v && v.id === w.id) {
      if (v.to > v.from && v.from >= w.from - 1 && v.to <= w.to + 1) setWinState({ from: v.from, to: v.to })
      if (TABS.some(([id]) => id === v.tab)) setTab(v.tab)
      const keys = w.nodes.filter((n) => v.focus.includes(n.label)).map((n) => n.key)
      if (keys.length) { setFocus(keys); keptFocus.current = true }
    }
    try { localStorage.setItem(LAST_KEY, w.id) } catch { /* private mode */ }
  }, [])

  useEffect(() => {
    const v = readView()
    let id = v?.id || null
    if (id) pending.current = v
    else { try { id = localStorage.getItem(LAST_KEY) } catch { /* private mode */ } }
    if (id) mdApi.get(id).then(open).catch(() => { pending.current = null })
    // A link pasted while the page is open names another view.
    const onHash = () => {
      setHashTick((k) => k + 1)
      const nv = readView()
      if (nv?.id && nv.id !== wsRef.current?.id) { pending.current = nv; mdApi.get(nv.id).then(open).catch(() => {}) }
    }
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  }, [open])
  const wsRef = useRef(null)
  wsRef.current = ws

  // The address follows the view, so a link or a bookmark opens the same window, tab and
  // processes. Replaced, not pushed: zooming is not navigation, and Back is on the page.
  useEffect(() => {
    if (!ws || !onThisPage()) return
    const labels = focus.map((k) => ws.nodes.find((n) => n.key === k)?.label).filter(Boolean)
    const q = new URLSearchParams()
    if (win) { q.set('from', win.from.toFixed(0)); q.set('to', win.to.toFixed(0)) }
    if (tab !== 'account') q.set('tab', tab)
    if (labels.length) q.set('focus', labels.join(','))
    const want = `#diagnose/ftdc/${ws.id}${q.toString() ? `?${q}` : ''}`
    if (location.hash !== want) history.replaceState(history.state, '', want)
  }, [ws, win, tab, focus, hashTick])

  useEffect(() => {
    if (!ws) return undefined
    let live = true
    mdApi.reading(ws.id, win).then((r) => {
      if (!live) return
      setRaw(r)
      // Start on the process with the most to say.
      if (!win && !keptFocus.current) {
        const worst = ws.nodes.filter((n) => n.capture).map((n) => [n, (r.nodes[n.key]?.crit || 0) * 100 + (r.nodes[n.key]?.warn || 0)]).sort((a, b) => b[1] - a[1])[0]
        if (worst && worst[1] > 0) setFocus((f) => (f.length === 1 ? [worst[0].key] : f))
      }
    }).catch((e) => live && setErr(e.message))
    return () => { live = false }
  }, [ws, win])

  const setWin = useCallback((w) => {
    setWinState((cur) => {
      if (w && w.to - w.from < 2) return cur
      if (cur) setStack((s) => [...s.slice(-9), cur])
      return w
    })
  }, [])
  const back = () => { setStack((s) => { const prev = s[s.length - 1]; setWinState(prev || null); return s.slice(0, -1) }) }
  const onFocus = (key, add) => setFocus((f) => (add ? (f.includes(key) ? (f.length > 1 ? f.filter((k) => k !== key) : f) : [...f, key]) : [key]))
  const onExplain = (node, w) => { setExplainReq({ node, win: w }); setFocus([node]); setTab('explore') }

  // Marks: a note on a stretch, with the view it was made in.
  const [composer, setComposer] = useState(null)
  const onNote = (m) => {
    const labels = focus.map((k) => ws?.nodes.find((n) => n.key === k)?.label).filter(Boolean)
    setComposer({ tab, focus: labels, ...m, from: m.from ?? (win?.from ?? ws.from), to: m.to ?? (win?.to ?? ws.to), text: m.text ?? '' })
  }
  const onMark = (m) => {
    const whole = m.from <= ws.from + 1 && m.to >= ws.to - 1
    setWin(whole ? null : { from: m.from, to: m.to })
    if (m.tab && TABS.some(([id]) => id === m.tab)) setTab(m.tab)
    const keys = ws.nodes.filter((n) => (m.focus || []).includes(n.label)).map((n) => n.key)
    if (keys.length) { setFocus(keys); keptFocus.current = true }
  }
  const saveMark = async (m) => {
    try {
      const marks = await mdApi.saveMark(ws.id, m)
      setWs((cur) => (cur && cur.id === ws.id ? { ...cur, marks } : cur))
      setComposer(null)
    } catch (e) { setErr(e.message) }
  }
  const deleteMark = async (m) => {
    try {
      const marks = await mdApi.deleteMark(ws.id, m.id)
      setWs((cur) => (cur && cur.id === ws.id ? { ...cur, marks } : cur))
      setComposer(null)
    } catch (e) { setErr(e.message) }
  }

  // Keys, while this page is the one shown and nothing is being typed into.
  const [keysHelp, setKeysHelp] = useState(false)
  const keyState = useRef({})
  keyState.current = { ws, win, reading, setWin, back, setTab }
  useEffect(() => {
    const onKey = (e) => {
      const { ws: w, win: cur, reading: rd, setWin: sw, back: bk, setTab: st } = keyState.current
      if (!w || !onThisPage() || e.metaKey || e.ctrlKey || e.altKey) return
      const t = e.target
      if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return
      const from = cur?.from ?? w.from
      const to = cur?.to ?? w.to
      const span = to - from
      const clamp = (a, b) => {
        const len = Math.min(b - a, w.to - w.from)
        let lo = Math.max(w.from, a)
        if (lo + len > w.to) lo = w.to - len
        return lo <= w.from && lo + len >= w.to ? null : { from: lo, to: lo + len }
      }
      const roots = (rd?.findings || []).filter((f) => !f.cause && (f.worst || f.level) !== 'info' && f.to - f.from < 0.6 * (w.to - w.from)).sort((a, b) => a.from - b.from)
      const mid = (from + to) / 2
      let done = true
      if (/^[1-6]$/.test(e.key)) st(TABS[Number(e.key) - 1][0])
      else if (e.key === 'Escape') { if (keysHelp) setKeysHelp(false); else sw(null) }
      else if (e.key === 'b') bk()
      else if (e.key === '?') setKeysHelp((v) => !v)
      else if (e.key === '=' || e.key === '+') sw(clamp(mid - span / 4, mid + span / 4))
      else if (e.key === '-') sw(clamp(mid - span, mid + span))
      else if (e.key === 'ArrowLeft') sw(clamp(from - span / 2, to - span / 2))
      else if (e.key === 'ArrowRight') sw(clamp(from + span / 2, to + span / 2))
      else if (e.key === ']' || e.key === '[') {
        const next = e.key === ']' ? roots.find((f) => f.from > mid + 1) : [...roots].reverse().find((f) => f.to < mid - 1 || f.from < mid - 1)
        if (next) { const pad = Math.max(60, (next.to - next.from) * 0.6); sw(clamp(next.from - pad, next.to + pad)) }
      } else done = false
      if (done) e.preventDefault()
    }
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  }, [keysHelp])

  // reopen reads the same nodes again and stays on the tab and window the reader is on.
  const reopen = async () => {
    setBusy(true)
    try {
      const w = await mdApi.open(ws.stackId, ws.nodes.filter((n) => n.nodeId).map((n) => n.nodeId))
      const keep = { tab, focus: focus.map((k) => ws.nodes.find((n) => n.key === k)?.label) }
      open(w)
      setTab(keep.tab)
      const again = w.nodes.filter((n) => keep.focus.includes(n.label)).map((n) => n.key)
      if (again.length) setFocus(again)
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  if (!ws) {
    return (
      <div className="space-y-4">
        <div>
          <h2 className="text-lg font-semibold text-fg">MongoDB Diagnosis</h2>
          <p className="mt-1 max-w-3xl text-sm leading-relaxed text-muted">
            Every mongod and mongos writes what it was doing once a second, with no configuration. This reads that record, and the log beside it, for one process or a whole cluster, and says what happened: when, to whom, what caused what, with the samples to check it against.
          </p>
        </div>
        {err && <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err}</div>}
        <Sources onOpen={open} busy={busy} setBusy={setBusy} setErr={setErr} refresh={refresh} />
      </div>
    )
  }
  const span = win ? win.to - win.from : ws.to - ws.from
  // Sixteen rows pinned to the top of the page leave no page; past a handful of processes
  // the timeline shows the chosen ones once the reader has left the account, or has
  // scrolled down it.
  const isCompact = compact ?? (ws.nodes.length > 6 && (stuck || (tab !== 'account' && tab !== 'cluster')))
  const counts = reading ? reading.findings.filter((f) => !f.cause).reduce((a, f) => ({ ...a, [f.worst || f.level]: (a[f.worst || f.level] || 0) + 1 }), {}) : {}
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0">
          <h2 className="truncate text-lg font-semibold text-fg">{ws.label}</h2>
          <p className="text-xs text-muted">{ws.nodes.length} process{ws.nodes.length === 1 ? '' : 'es'} · {stamp(ws.from)} to {clock(ws.to)} · {dur(ws.to - ws.from)}{ws.logBundle ? ' · with logs' : ''} · times in {tz === 'utc' ? 'UTC' : 'your local time'}</p>
        </div>
        <span className="flex gap-1.5">
          {counts.crit > 0 && <Badge tone="danger">{counts.crit} critical</Badge>}
          {counts.warn > 0 && <Badge tone="warning">{counts.warn} warning{counts.warn === 1 ? '' : 's'}</Badge>}
          {reading && !counts.crit && !counts.warn && <Badge tone="success">nothing raised</Badge>}
        </span>
        <span className="ml-auto flex items-center gap-2">
          <Hint text="Keys: 1–6 tabs · ← → move the window · + − zoom · ] [ next and previous finding · Esc whole capture · b back · ? this list"><button type="button" className="rounded border px-1.5 py-0.5 font-mono text-[11px] text-muted hover:bg-surface2" onClick={() => setKeysHelp((v) => !v)}>?</button></Hint>
          <Button size="sm" variant="ghost" onClick={() => onNote({})}><Icon.Pencil size={13} /> Note this window</Button>
          <ReportButton ws={ws} reading={reading} win={win} />
          <CopyLink />
          {ws.source === 'stack' && <Button size="sm" variant="outline" disabled={busy} onClick={reopen}><Icon.Refresh size={13} /> {busy ? 'Reading…' : 'Read again'}</Button>}
          <Button size="sm" variant="ghost" onClick={() => { setWs(null); try { localStorage.removeItem(LAST_KEY) } catch { /* private mode */ } }}>Another capture</Button>
        </span>
      </div>
      {composer && (
        <div className="rounded-lg border border-primary/40 bg-surface px-3 py-2">
          <div className="mb-1 flex items-center gap-2 text-[12px]">
            <span className="font-medium text-fg">{composer.id ? 'Mark' : 'New mark'}</span>
            <span className="font-mono text-muted">{clock(composer.from)} – {clock(composer.to)} ({dur(composer.to - composer.from)})</span>
            {composer.focus?.length > 0 && <span className="text-muted">· {composer.focus.join(', ')}</span>}
          </div>
          <textarea
            autoFocus rows={3} value={composer.text} onChange={(e) => setComposer({ ...composer, text: e.target.value })}
            onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) saveMark(composer); if (e.key === 'Escape') setComposer(null) }}
            placeholder="What you saw here, what you think, what to check next"
            className={`${inputCls} w-full px-2 py-1.5 text-[12.5px]`}
          />
          <div className="mt-1.5 flex items-center gap-2">
            <Button size="sm" disabled={!composer.text.trim()} onClick={() => saveMark(composer)}>Save</Button>
            <Button size="sm" variant="ghost" onClick={() => setComposer(null)}>Cancel</Button>
            {composer.id && <Button size="sm" variant="ghost" onClick={() => deleteMark(composer)}><Icon.Trash size={12} /> Remove</Button>}
            <span className="ml-auto text-[11px] text-muted">Kept with the workspace, and carried to the next reading of the stack · ⌘↵ to save</span>
          </div>
        </div>
      )}
      {keysHelp && (
        <div className="rounded-lg border bg-surface px-3 py-2 text-[12px] text-fg">
          <div className="mb-1 flex items-center"><span className="font-medium">Keys</span><button type="button" className="ml-auto text-muted hover:text-fg" onClick={() => setKeysHelp(false)}>close</button></div>
          <div className="grid gap-x-6 gap-y-0.5 sm:grid-cols-2 lg:grid-cols-3">
            {[['1 – 6', 'the tabs, in order'], ['← →', 'move the window by half its width'], ['+  −', 'zoom in and out around its middle'], [']  [', 'the next and previous finding'], ['Esc', 'the whole capture'], ['b', 'back to the window before'], ['?', 'this list']].map(([k, w]) => <div key={k}><span className="inline-block w-14 font-mono text-muted">{k}</span>{w}</div>)}
          </div>
          <p className="mt-1 text-[11px] text-muted">The address of the page holds the window, the tab and the chosen processes: copy it, or bookmark it, to come back to this view.</p>
        </div>
      )}
      {err && <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err} <button type="button" className="underline" onClick={() => setErr(null)}>dismiss</button></div>}
      {(ws.notes || []).map((n, i) => <div key={i} className="rounded-lg border bg-surface2 px-3 py-2 text-xs text-muted">{fill(n)}</div>)}

      <div ref={topMark} className="h-px" />
      <div className="sticky top-0 z-20 rounded-xl border bg-surface/95 px-2 pb-1 pt-2 backdrop-blur">
        <div className="mb-1 flex flex-wrap items-center gap-2 px-1 text-xs">
          <span className="font-medium text-fg">{win ? `${clock(win.from)} – ${clock(win.to)}` : 'The whole capture'}</span>
          <span className="text-muted">{dur(span)}</span>
          {win && <button type="button" className="rounded bg-surface2 px-2 py-0.5 text-fg hover:opacity-80" onClick={() => setWin(null)}>Whole capture</button>}
          {stack.length > 0 && <button type="button" className="rounded bg-surface2 px-2 py-0.5 text-fg hover:opacity-80" onClick={back}>Back</button>}
          {[['15 min', 900], ['1 h', 3600], ['6 h', 21600]].filter(([, s]) => s < ws.to - ws.from).map(([w, s]) => (
            <button key={w} type="button" className="rounded bg-surface2 px-2 py-0.5 text-fg hover:opacity-80" onClick={() => setWin({ from: ws.to - s, to: ws.to })}>last {w}</button>
          ))}
          {ws.nodes.length > 4 && <button type="button" className="rounded bg-surface2 px-2 py-0.5 text-fg hover:opacity-80" onClick={() => setCompact(!isCompact)}>{isCompact ? `Show all ${ws.nodes.length} processes` : 'Show only the chosen'}</button>}
          <span className="ml-auto hidden text-muted lg:inline">Drag across the timeline or any chart to zoom everything · double-click to reset</span>
        </div>
        <Timeline ws={ws} reading={reading} win={win} onWin={setWin} bus={bus} focus={focus} onFocus={onFocus} compact={isCompact} onMark={onMark} />
        <div className={`flex-wrap gap-x-3 gap-y-0.5 px-1 pb-1 text-[10.5px] text-muted ${stuck ? 'hidden' : 'flex'}`}>
          {['PRIMARY', 'SECONDARY', 'STARTUP2', 'DOWN'].map((s) => <span key={s} className="inline-flex items-center gap-1"><span className="inline-block h-2 w-3 rounded-sm" style={{ background: STATE_COLOR[s] }} />{s === 'STARTUP2' ? 'starting / recovering' : s.toLowerCase()}</span>)}
          <span className="inline-flex items-center gap-1"><span className="inline-block h-2 w-3 rounded-sm" style={{ background: '#22B8CF' }} />router</span>
          <span>blank: no samples</span>
          {ws.logBundle && <span className="inline-flex items-center gap-1"><span className="inline-block h-0.5 w-3" style={{ background: 'var(--warning)' }} /><span className="inline-block h-0.5 w-3" style={{ background: 'var(--danger)' }} />above a row: its log's warnings and errors</span>}
        </div>
      </div>

      <div className={pageTabs}>
        {TABS.map(([id, label]) => <button key={id} type="button" className={pageTab(tab === id)} onClick={() => setTab(id)}>{label}</button>)}
      </div>
      {tab === 'account' && <Account ws={ws} focus={focus} reading={reading} bus={bus} onWin={setWin} onExplain={onExplain} onStatements={(w) => { setWin(w); setTab('statements') }} win={win} onNote={onNote} onMark={onMark} />}
      {tab === 'charts' && <ChartsTab ws={ws} focus={focus} win={win} bus={bus} onWin={setWin} reading={reading} />}
      {tab === 'explore' && <Explore ws={ws} focus={focus} win={win} bus={bus} onWin={setWin} explainReq={explainReq} clearExplain={() => setExplainReq(null)} />}
      {tab === 'logs' && <LogsTab ws={ws} win={win} focus={focus} bus={bus} onWin={setWin} onStale={() => mdApi.get(ws.id).then((w) => setWs((cur) => (cur && cur.id === w.id ? w : cur))).catch(() => {})} />}
      {tab === 'statements' && <StatementsTab ws={ws} win={win} focus={focus} onReopen={reopen} />}
      {tab === 'cluster' && <ClusterTab ws={ws} reading={reading} onFocus={onFocus} win={win} />}
    </div>
  )
}

export { LEVEL_TONE, LEVEL_WORD }
