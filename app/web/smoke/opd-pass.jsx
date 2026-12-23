// Operator debugger, the pass view: its model and its parts. opd-pass.json is three passes of the PXC
// operator 1.20.0 put together by hand on its real functions, lines, messages and StatefulSet
// (e2e-tests/init-deploy/compare): one that restarted a pod, the quiet one before it, and one known from
// the log only. Their times are the mockup's.
import { renderToString } from 'react-dom/server'
import fx from './opd-pass.json'
import * as P from '../src/lib/opdPass.js'
import Chain from '../src/pages/opdebug/Chain.jsx'
import RowDetail from '../src/pages/opdebug/CallDetail.jsx'
import { CompareBody, PickList } from '../src/pages/opdebug/ComparePasses.jsx'
import DiffView from '../src/pages/opdebug/DiffView.jsx'
import { EffectsBody } from '../src/pages/opdebug/EffectsTab.jsx'
import { PassBody } from '../src/pages/opdebug/PassView.jsx'
import Waterfall from '../src/pages/opdebug/Waterfall.jsx'

const noop = () => {}
const is = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${w}`); return html }
const hasNot = (html, ...no) => { for (const w of no) if (html.includes(w)) throw new Error(`should not say ${w}`); return html }
const draw = (el) => renderToString(el).replace(/<!-- -->/g, '')

const pass = fx.pass_, quiet = fx.quiet, watched = fx.watched
const call = (id) => pass.calls.find((c) => c.id === id)
const ctxOf = (over = {}) => ({ src: 'live:3/f1', target: { level: 'step' }, level: 'trace', driving: true, passes: [pass, quiet, watched], api: {}, call: async () => ({}), send: noop, attached: async (f) => f?.(), goto: noop, openPass: noop, closePass: noop, notify: noop,
  state: { level: 'trace', status: 'running', markers: [], groups: { api: true, db: true, exec: false, reads: false }, stops: [] }, ...over })

export default async function checks(check) {
  check('opd pass: lengths of time', () => {
    is([0, 850, 3100, 9960, 410000, 999600, 1440000, 61000000, 125000000, -1].map(P.opdUs), ['0 µs', '850 µs', '3.1 ms', '10 ms', '410 ms', '1.00 s', '1.44 s', '1 min 1 s', '2 min 5 s', ''], 'lengths')
    return 'ok'
  })
  check('opd pass: a call lands under its step, and time no marker covers is a gap', () => {
    const { rows, total } = P.opdWaterfall(pass)
    is(total, 2310000, 'total')
    const at = (key) => rows.find((r) => r.key === key)
    is([at('c1').depth, at('c3').depth, at('c5').depth], [0, 1, 1], 'depths')
    if (rows.indexOf(at('c7')) < rows.findIndex((r) => r.name === 'Smart update')) throw new Error('the delete stands outside its step')
    const gap = rows.filter((r) => r.type === 'gap')
    if (!gap.some((g) => g.startUs === 219000 && g.durUs === 421000 && g.depth === 1)) throw new Error(`no gap inside Deploy: ${JSON.stringify(gap.map((g) => [g.startUs, g.durUs]))}`)
    is(P.opdWaterfall(pass, { gaps: false }).rows.length, 13, 'rows without gaps')
    is(P.opdWaterfall(pass, { gaps: false, closed: new Set(['s3']) }).rows.length, 10, 'with a step closed')
    return 'ok'
  })
  check('opd pass: overlapping calls, a running pass and an unknown step', () => {
    const p = { how: 'traced', start: 1, durMs: -1, steps: [{ step: 'a', name: 'A', depth: 0, startUs: 0, durUs: -1 }, { step: 'b', name: 'B', depth: 1, startUs: 100, durUs: 50000 }], calls: [{ id: 'x', group: 'api', verb: 'Get', startUs: 10000, durUs: 20000 }, { id: 'y', group: 'db', verb: 'Query', startUs: 15000, durUs: 60000 }, { id: 'z', group: 'api', verb: 'Get', step: 'none', startUs: 74000, durUs: -1 }] }
    const w = P.opdWaterfall(p, { gaps: false })
    is(w.total, 75000, 'as far as it is known')
    is(w.rows.map((r) => [r.key, r.depth]), [['s0', 0], ['s1', 1], ['cx', 2], ['cy', 2], ['cz', 1]], 'nesting')
    const s = P.opdSplit({ ...p, durMs: 80 })
    is(Math.round(s.reduce((n, x) => n + x.us, 0)), 80000, 'every moment counted once')
    is(s.find((x) => x.id === 'db').us, 60000, 'the database')
    return 'ok'
  })
  check('opd pass: a call whose marker was taken off does not claim the rest of the pass', () => {
    const p = { durMs: 100, start: 0, controller: 'c', object: 'd/x', steps: [{ step: 'a', name: 'A', depth: 0, startUs: 0, durUs: -1 }, { step: 'b', name: 'B', depth: 0, startUs: 40000, durUs: 60000 }], calls: [{ id: '1', group: 'db', step: 'a', startUs: 10000, durUs: -1, text: 'admin: {ping: 1}', host: 'm-rs0-0.m:27017,m-rs0-1.m:27017' }] }
    is(P.opdSplit(p).map((x) => [x.id, x.us]), [['step', 100000]], 'the split')
    const { rows } = P.opdWaterfall(p, { gaps: false })
    is(rows.map((r) => [r.name, r.running, r.lost]), [['A', false, true], ['Command on the 2 members of m-rs0', false, true], ['B', false, false]], 'rows')
    const h = renderToString(<Waterfall pass={p} gaps={false} />)
    has(h, 'no end seen')
    is(P.opdWaterfall({ ...p, durMs: -1 }, { gaps: false }).rows[0].running, true, 'a pass that runs')
    return h
  })

  check('opd pass: a fold of the server\'s diff opens from the object as it was', () => {
    const before = 'a: 1\nb: 2\nc: 3\nd: 4\ne: 5\n'
    const diff = [{ op: '@', text: '2 lines the same' }, { op: ' ', text: 'c: 3' }, { op: '-', text: 'd: 4' }, { op: '+', text: 'd: 9' }]
    is(P.opdWholeDiff(diff, before).map((l) => l.op + l.text), [' a: 1', ' b: 2', ' c: 3', '-d: 4', '+d: 9', ' e: 5'], 'whole')
    is(P.opdWholeDiff(diff, 'other: 1\n') === diff, true, 'another object')
    return 'ok'
  })

  check('opd pass: where the time went adds up', () => {
    const s = P.opdSplit(pass)
    is(s.reduce((n, x) => n + x.us, 0), 2310000, 'sum')
    is(s.find((x) => x.id === 'db').us, 798000, 'database')
    has(P.opdSplitText(pass), '798 ms (35 %) waiting for the database')
    return 'ok'
  })
  check('opd pass: zoom stays inside the pass', () => {
    const T = 2310000
    is(P.opdZoom(null, T, 2, 0), { from: 0, to: T / 2 }, 'at its start')
    const end = P.opdZoom(null, T, 4, T)
    is(end.to, T, 'at its end')
    is(P.opdZoom(end, T, 0.1), null, 'out again')
    const v = P.opdZoomTo(P.opdWaterfall(pass).rows.find((r) => r.key === 'c7'), T)
    const row = P.opdWaterfall(pass, { view: v }).rows.find((r) => r.key === 'c7')
    if (row.width < 70 || row.left < 0 || row.left + row.width > 100) throw new Error(`${row.left} ${row.width}`)
    is(P.opdWaterfall(pass, { view: v }).rows.find((r) => r.key === 's0').out, 'before', 'a row outside the view')
    is(P.opdTicks(0, T, 5), [0, 500000, 1000000, 1500000, 2000000], 'ticks')
    return 'ok'
  })
  check('opd pass: the diff of a real StatefulSet folds to its changed line', () => {
    const c = call('3'), d = P.opdCallDiff(c)
    is(P.opdDiffCounts(d), { add: 1, del: 1, same: c.sent.trim().split('\n').length - 1 }, 'counts')
    is(P.opdDiffChanges(d), [{ key: 'percona.com/configuration-hash', was: '4be1f0c2', now: '9c20aa71', op: '~' }], 'changes')
    is(P.opdCallNote(c), 'configuration-hash 4be1f0c2 → 9c20aa71', 'note')
    const f = P.opdFoldDiff(d)
    is(f[0].path, ['spec', 'template'], 'where the change is')
    is(f.reduce((n, r) => n + (r.fold || 1), 0), d.length, 'no line lost')
    is(P.opdCallNote(call('8')), 'state ready → initializing, and 1 more', 'the diff the server made')
    is(P.opdCallNote(call('4')), 'sent unchanged', 'a write that changed nothing')
    has(draw(<DiffView diff={d} />), '1 line removed, 1 added', 'spec.template', 'removed: ', 'added: ')
    return 'ok'
  })
  check('opd pass: the line diff is a real diff', () => {
    const rnd = (n) => { let s = n; return () => (s = (s * 1103515245 + 12345) % 2147483648) / 2147483648 }
    for (let k = 1; k <= 60; k++) {
      const r = rnd(k), mk = () => Array.from({ length: Math.floor(r() * 14) }, () => 'abcd'[Math.floor(r() * 4)])
      const a = mk(), b = mk(), d = P.opdLineDiff(a.join('\n'), b.join('\n'))
      is(d.filter((l) => l.op !== '+').map((l) => l.text), a, `before ${k}`)
      is(d.filter((l) => l.op !== '-').map((l) => l.text), b, `after ${k}`)
    }
    return 'ok'
  })
  check('opd pass: names of calls', () => {
    is(['1', '3', '5', '7', '8'].map((i) => P.opdCallName(call(i))), ['GET pxc/odpxc', 'UPDATE statefulset/odpxc-pxc', 'SQL on odpxc-pxc-0', 'DELETE pod/odpxc-pxc-2', 'UPDATE pxc/odpxc (status)'], 'names')
    is(P.opdKubectl(pass).split('\n').length, 2, 'kubectl lines: the write that changed nothing is left out')
    return 'ok'
  })
  check('opd pass: Stop here next time makes a stop for this object', () => {
    const rows = P.opdWaterfall(pass).rows, row = (k) => rows.find((r) => r.key === k)
    const trace = { id: pass.steps[3].marker, kind: 'trace', func: pass.steps[3].func, exprs: ['x'], group: 'step', label: 'Smart update' }
    const m = P.opdStopMarker(row('s3'), pass, [trace])
    is([m.id, m.kind, m.object, m.exprs, m.group], [trace.id, 'stop', 'default/odpxc', ['x'], ''], 'the marker of the row, turned')
    is([P.opdHasStop(m, [trace]), P.opdHasStop(m, [m])], [false, true], 'is it there')
    const c = P.opdStopMarker(row('c7'), pass, [])
    is([c.file, c.line], ['pkg/controller/pxc/upgrade.go', 310], 'a call stops at the operator’s own line')
    is([P.opdStopMarker(row('c5'), pass, []), P.opdStopMarker(rows.find((r) => r.type === 'gap'), pass, [])], [null, null], 'nowhere to stop')
    return 'ok'
  })
  check('opd pass: earlier, later and what to compare with', () => {
    const other = { ...quiet, id: 'o', object: 'default/other' }
    const l = [pass, quiet, watched, other]
    const n = P.opdNeighbours(quiet, l)
    is([n.earlier.id, n.later.id], ['l-77', 't-26f6'], 'neighbours')
    is(P.opdOfferPasses(pass, l).map((p) => p.id), ['t-19aa', 'l-77'], 'offered')
    has(draw(<PickList pass={pass} list={l} onPick={noop} />), 'the one before', 'Show 1 that was not traced')
    return 'ok'
  })
  check('opd pass: the page of a traced pass', () => {
    const html = draw(<PassBody ctx={ctxOf()} pass={pass} list={[pass, quiet, watched]} />)
    has(html, 'What happened', 'restarted odpxc-pxc-2', 'configuration-hash 4be1f0 → 9c20aa', 'Where the time went', 'UPDATE statefulset/odpxc-pxc', 'paused for 3.1 ms in total by 9 markers.', 'debug build', 'Result{RequeueAfter: 5s}, err = nil', 'It asks to run again after 5s.',
      'apply changes to secondary pod', '+2.14 s', 'Stop here next time', 'Compare with…', 'Add to an investigation', 'Copy as kubectl', 'By hand', 'Report', 'commands in pods, turn on', 'Open the line that sent it', 'Show it in States', '1 line removed, 1 added')
    return hasNot(html, 'mean nothing', 'undefined', 'NaN')
  })
  check('opd pass: a pass with a stop in it', () => {
    const html = draw(<PassBody ctx={ctxOf()} pass={{ ...pass, stopped: true }} list={[]} />)
    has(html, 'The operator was stopped inside this pass, so its times mean nothing.', 'not real')
    return hasNot(html, '798 ms (35 %)', '2.31 s</h2>')
  })
  check('opd pass: a failure is what it opens on', () => {
    const bad = { ...pass, err: 'delete pod: denied', calls: pass.calls.map((c) => (c.id === '7' ? { ...c, err: 'pods "odpxc-pxc-2" is forbidden' } : c)) }
    return has(draw(<PassBody ctx={ctxOf()} pass={bad} />), 'It failed: ', 'delete pod: denied', 'Failed: ')
  })
  check('opd pass: a pass known from the log offers to trace the next', () => {
    const html = draw(<PassBody ctx={ctxOf({ level: 'watch' })} pass={watched} list={[pass, watched]} />)
    has(html, 'What is known of this pass', 'known from the operator&#x27;s log', 'Trace the next one', 'inferred', 'connection refused', 'Reconciler error')
    hasNot(html, 'Where the time went', 'Stop here next time')
    return has(draw(<PassBody ctx={ctxOf({ level: 'watch', target: { level: 'watch', why: 'It runs the released image.' } })} pass={{ ...watched, how: 'metrics' }} />), 'It runs the released image.', 'counters only')
  })
  check('opd pass: a chip opens its value, call and line', () => {
    const html = draw(<Chain ctx={ctxOf()} chain={pass.chain} open={1} at={pass.start} />)
    has(html, 'percona.com/configuration-hash: 9c20aa71', 'Show its call below', 'upgrade.go:167', 'traced')
    has(draw(<Chain ctx={ctxOf()} chain={pass.chain} open={0} at={pass.start} />), 'o=5b7c-1')
    return has(draw(<Chain ctx={ctxOf()} chain={pass.chain} />), 'except the dashed ones')
  })
  check('opd pass: a row in full', () => {
    const row = (k) => P.opdWaterfall(pass).rows.find((r) => r.key === k)
    has(draw(<RowDetail ctx={ctxOf()} row={row('c5')} pass={pass} />), 'SHOW STATUS LIKE', 'Copy the statement')
    has(draw(<RowDetail ctx={ctxOf()} row={row('c4')} pass={pass} />), 'the cluster changed nothing')
    has(draw(<RowDetail ctx={ctxOf()} row={row('s3')} pass={pass} />), 'sfs.StatefulSet().Name', 'Open its code')
    return has(draw(<Waterfall pass={pass} selected="c3" />), 'aria-pressed="true"', 'Zoom in')
  })
  check('opd pass: two passes on one scale', () => {
    const rows = (p) => P.opdWaterfall(p, { scale: 2310000, gaps: false }).rows
    const pairs = P.opdPairRows(rows(quiet), rows(pass))
    is(pairs.filter((p) => !p.a).map((p) => p.b.name), ['UPDATE statefulset/odpxc-pxc', 'Smart update', 'SQL on odpxc-pxc-0', 'SQL on odpxc-pxc-2', 'DELETE pod/odpxc-pxc-2'], 'only the later one')
    if (pairs.find((p) => p.a?.name === 'Deploy').a.width > 16) throw new Error('not one scale')
    const html = draw(<CompareBody ctx={ctxOf()} diff={fx.diff} here={pass.id} onClose={noop} onOpen={noop} />)
    has(html, 'found the same hash and stopped after Deploy', 'Steps', 'Calls', 'Values', 'not in this pass', ', this pass', 'Open the pass at')
    hasNot(draw(<CompareBody ctx={ctxOf()} diff={{ ...fx.diff, B: { ...pass, stopped: true } }} here={pass.id} />), '>Time <')
    return html
  })
  check('opd effects: what it wrote, filtered', () => {
    const all = P.opdEffects([pass, quiet, watched])
    is(all.length, 12, 'calls')
    is(P.opdFilterEffects(all, {}).length, 6, 'writes')
    is(P.opdFilterEffects(all, { noop: false }).length, 3, 'writes that changed something')
    is(P.opdFilterEffects(all, { kind: 'Pod', verb: 'Delete' }).map((r) => r.call.id), ['7'], 'by kind and verb')
    is(P.opdFilterEffects(all, { group: 'all', q: 'wsrep pxc-2' }).map((r) => r.call.id), ['6'], 'by text')
    const html = draw(<EffectsBody ctx={ctxOf()} start={{ open: 't-26f6/3' }} />)
    return has(html, 'UPDATE statefulset/odpxc-pxc', '1 line removed, 1 added', 'Made by the pass at', 'has not been stopped', 'Open the cluster in States', 'Hide 3 sent unchanged')
  })
  check('opd effects: since the last stop', () => {
    const all = P.opdEffects([pass, quiet])
    const at = pass.start + 1000
    is(P.opdSinceStop({ stops: [{ n: 1, at: 1, until: 2 }, { n: 2, at: at - 50, until: at }] }, all).says, 'Since stop 2 the operator made 2 writes. It also made 1 database call.', 'after it ran on')
    is(P.opdSinceStop({ stops: [{ n: 1, at: pass.start + 9000, until: pass.start + 9500 }] }, all).says, 'Since stop 1 the operator wrote nothing.', 'nothing')
    is(P.opdSinceStop({ stop: { n: 4, at, since: [call('4'), call('5')] }, stops: [] }, all).says, 'Between stop 3 and stop 4 the operator made 1 write, which changed nothing. It also made 1 database call.', 'while stopped')
    return 'ok'
  })
  check('opd effects: in Watch it says why it is empty', () => has(draw(<EffectsBody ctx={ctxOf({ passes: [watched], level: 'watch' })} />), 'Watch does not see what the operator sends', 'Start tracing'))
  check('opd effects: a pass that still runs is read again', () => {
    const p = [{ id: 'a', how: 'traced', durMs: -1 }, { id: 'b', how: 'traced', durMs: 5 }, { id: 'c', how: 'log', durMs: -1 }]
    if (P.opdRunning(p).map((x) => x.id).join() !== 'a' || P.opdUnread(p, new Map()).map((x) => x.id).join() !== 'b') throw new Error('the wrong passes')
    return 'ok'
  })
  check('opd effects: reads are off until asked for', () => has(draw(<EffectsBody ctx={ctxOf()} start={{ group: 'reads' }} />), 'Reads are not recorded.', 'Record reads'))
}
