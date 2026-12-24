// Operator Summary, the Timeline: its model and its parts. ops-time.json is GET /api/opsummary/timeline
// for app/testdata/cluster-dump.tar.gz, a real capture: a rolling update asked for 200Gi of memory, and
// cluster1-pxc-2 found no node.
import { renderToString } from 'react-dom/server'
import fx from './ops-time.json'
import { ctxOf } from './ops-shell.jsx'
import * as T from '../src/lib/opsTime.js'
import { setTimeZoneMode } from '../src/lib/time.js'
import { Around, LogGroups, OrderCard } from '../src/pages/opsum/TimeAround.jsx'
import TimeLanes, { Legend, Track } from '../src/pages/opsum/TimeLanes.jsx'
import { Windows } from '../src/pages/opsum/TimelineTab.jsx'

const noop = () => {}
const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1500)}`); return s }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1500)}`); return s }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const utc = (fn) => () => { setTimeZoneMode('utc'); try { return fn() } finally { setTimeZoneMode('local') } }
const whole = T.wholeView(fx)
const lane = (label) => fx.lanes.find((l) => l.label === label)
const lanes = (over = {}) => <TimeLanes tl={fx} lanes={fx.lanes} moments={fx.moments} whole={whole} view={null} onView={noop} at={fx.at} onSelect={noop} onObject={noop} {...over} />

const checks = [
  ['twenty thousand marks are drawn as a few hundred columns', () => {
    const list = Array.from({ length: 20000 }, (_, i) => ({ at: i * 1000, tone: i === 7001 ? 'bad' : 'none', n: i }))
    const view = { from: 0, to: 20000 * 1000 }
    const cols = T.columnsOf(list, view, 900)
    if (cols.length > 225) throw new Error(`${cols.length} columns`)
    same(cols.reduce((n, c) => n + c.n, 0), 20000, 'none is lost'); same(cols.filter((c) => c.tone === 'bad').length, 1, 'the one failure is seen')
    const t0 = performance.now(); html(<Track bars={[]} list={list} view={view} width={900} />); if (performance.now() - t0 > 400) throw new Error('slow')
    same(T.columnsOf(list, { from: 5e6, to: 5.01e6 }, 900).length, 11, 'only what is in the view')
  }],
  ['bars and spans stay inside the view', () => {
    const v = { from: 1000, to: 2000 }
    same(T.barsOf([{ from: 0, to: 1500, tone: 'good', text: 'a' }, { from: 1500, to: 9000, tone: 'bad', text: 'b' }, { from: 0, to: 900, tone: 'warn' }], v, 100), [{ a: 0, w: 50, tone: 'good', text: 'a' }, { a: 50, w: 50, tone: 'bad', text: 'b' }])
    same(T.spansOf([{ at: 1100, end: 1500, tone: 'bad' }, { at: 1400, end: 1700, tone: 'bad' }, { at: 1100, end: 1900, tone: 'none' }], v, 100), [{ a: 10, z: 70, tone: 'bad' }])
  }],
  ['zoom, pan and the way back stay inside the window', () => {
    const w = { from: 0, to: 1e6 }
    same(T.zoom(w, w, 2, 0), { from: 0, to: 5e5 }); same(T.zoom({ from: 0, to: 5e5 }, w, 0.5), null, 'out again'); same(T.pan({ from: 0, to: 5e5 }, w, -1), { from: 0, to: 5e5 }); same(T.pan({ from: 0, to: 5e5 }, w, 1), { from: 25e4, to: 75e4 })
    same(T.reveal({ from: 0, to: 1e5 }, w, 9e5), { from: 85e4, to: 95e4 }); same(T.reveal(null, w, 5), null)
    const deep = T.zoom({ from: 0, to: 12e3 }, w, 8); same(deep.to - deep.from, T.MIN_SPAN, 'no closer')
    same(T.windowFor([{ id: '1h', from: 500 }, { id: 'all', from: 100 }], 300), 'all'); same(T.windowFor([{ id: '1h', from: 500 }, { id: 'all', from: 100 }], 700), '1h')
  }],
  ['the arrow keys go from record to record', () => {
    const l = [{ at: 10000 }, { at: 20000 }, { at: 20700 }, { at: 30000 }]
    same([T.step(l, 10000, 1), T.step(l, 20000, 1), T.step(l, 30000, 1), T.step(l, 20700, -1), T.step(l, 10000, -1)], [20000, 30000, null, 10000, null])
    same([{ key: 'ArrowLeft' }, { key: 'ArrowLeft', shiftKey: true }, { key: '+' }, { key: '0' }, { key: 'a' }, { key: 'ArrowLeft', metaKey: true }].map(T.keyOf), ['prev', 'earlier', 'in', 'whole', null, null])
    same(T.nearest([{ at: 100, tone: 'none' }, { at: 104, tone: 'bad' }], 101, 10).at, 104, 'the failure beside it'); same(T.nearest([{ at: 100, tone: 'bad' }], 200, 10), null)
  }],
  ['the real capture: the pod that found no node, and what led to it', utc(() => {
    same(lane('cluster1-pxc-2').bars.map((b) => b.tone), ['bad'])
    const s = has(html(lanes()), 'the last hour before the capture', 'cluster1-pxc-2', 'Galera', 'Operator', 'aria-valuetext="00:56:14"', 'Click a mark', 'capture', 'role="slider"')
    not(s, 'NaN', 'undefined', 'Infinity')
    return has(html(<OrderCard ctx={ctxOf()} tl={{ ...fx, orderProblem: 'p1' }} onSelect={noop} />), 'What the order shows', '00:56:00', '600M → 200Gi', 'Insufficient memory', 'that one caused the other is not', 'Inferred', 'Open the problem')
  })],
  ['lanes where nothing happened are one line', () => {
    const v = { from: fx.end - 60e3, to: fx.end }
    const l = T.byLane(fx.moments)
    if (T.isQuiet(lane('cluster1-pxc-2'), [], v)) throw new Error('a pod that is down is not quiet')
    same(T.isQuiet({ bars: [{ from: 0, to: fx.end, tone: 'good' }] }, [], v), true); same(T.isQuiet({ bars: [] }, l.get(lane('Galera').id), { from: whole.from, to: whole.to }), false)
    has(html(lanes({ view: v })), 'where nothing happened', 'aria-expanded="false"')
  }],
  ['what was recorded within 30 seconds, each with its line', utc(() => {
    const s = has(html(<Around ctx={ctxOf()} records={fx.around} at={fx.at} day={fx.end} onStep={noop} />), 'Around 00:56:14', 'demo-db/pods.yaml:', 'demo-db/events.yaml:', 'demo-db/cluster1-pxc-0/logs.txt:', 'Show the lines', 'database log', 'aria-current="true"')
    not(s, 'NaN', 'undefined')
    has(html(<Around ctx={ctxOf()} records={[]} at={fx.at} day={fx.end} onStep={noop} />), 'Nothing is recorded within 30 seconds')
    has(html(<Around ctx={ctxOf()} records={[]} at={fx.at} day={fx.end} onStep={noop} error="It broke." />), 'role="alert"')
    return has(html(<Around ctx={ctxOf()} records={[{ ...fx.around[0], going: true, count: 9, end: fx.end }]} left={2} at={fx.at} day={fx.end} onStep={noop} />), 'It repeated before and after', '×9', '2 more records')
  })],
  ['the page says which stretch it shows, and where the record thins', utc(() => {
    same(T.headline(whole, fx, false).split(', ')[1], 'the last hour before the capture')
    has(T.headline({ from: fx.end - 300e3, to: fx.end }, fx, true), 'a stretch of 5 min')
    same(T.timeLabel(Date.UTC(2026, 8, 21, 23, 0), fx.end), '21 Sep 23:00:00'); same(T.timeLabel(fx.end, fx.end), '01:06:27')
    if (!T.ticks({ from: fx.end - 7 * 864e5, to: fx.end }, 900).every((t) => /Sep/.test(t.label))) throw new Error('days without a date')
    return has(html(<Windows tl={fx} value="1h" onPick={noop} />), '1 hour', '24 hours', '7 days', 'Since creation', 'aria-pressed="true"')
  })],
  ['the chips keep their objects, and what belongs to none', () => {
    const only = T.filterTime(fx, (r) => r.name === 'cluster1-pxc-2')
    if (!only.lanes.some((l) => l.label === 'cluster1-pxc-2') || only.lanes.some((l) => l.label === 'cluster1-pxc-0') || !only.lanes.some((l) => l.label === 'Events')) throw new Error(only.lanes.map((l) => l.label).join())
    if (only.moments.some((m) => m.obj && m.obj.name !== 'cluster1-pxc-2')) throw new Error('another pod')
  }],
  ['no colour is alone', () => { has(html(<Legend />), 'healthy', 'degraded', 'failed', 'change', 'not recorded') }],
  ['the operator in short, and nothing without it', utc(() => {
    same(html(<LogGroups ctx={ctxOf()} view={null} day={fx.end} onSelect={noop} />), ''); same(html(<LogGroups ctx={ctxOf()} view={{ operators: [{ groups: [{ id: 'a', level: 'info', message: 'x', count: 4 }] }] }} day={fx.end} onSelect={noop} />), '')
    return has(html(<LogGroups ctx={ctxOf()} view={{ operators: [{ groups: [{ id: 'a', level: 'error', message: 'Reconciler error', count: 212, first: fx.start, last: fx.end, backoff: 'every 15 s' }] }] }} day={fx.end} onSelect={noop} />), '×212', 'every 15 s', 'A full bar is 212 lines', 'Operator tab')
  })],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, timeline: ${name}`, () => fn() || 'ok') }
