// Operator debugger: passes. The model, the list and the panels on a PXC cluster's passes, run by
// render.jsx.
import { renderToString } from 'react-dom/server'
import * as P from '../src/lib/opdPasses.js'
import PassesTab, { ANY } from '../src/pages/opdebug/PassesTab.jsx'
import PassList from '../src/pages/opdebug/PassList.jsx'
import MapPanel from '../src/pages/opdebug/MapPanel.jsx'
import OpLog from '../src/pages/opdebug/OpLog.jsx'
import Tiles from '../src/pages/opdebug/Tiles.jsx'
import { reduceMessage } from '../src/pages/opdebug/useSession.js'
import * as D from './opd-passes-data.js'

const is = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const html = (el) => renderToString(el).replace(/<!-- -->/g, '')
const has = (h, ...want) => { for (const w of want) if (!h.includes(w)) throw new Error(`missing ${w}`) }
const hasNot = (h, ...no) => { for (const w of no) if (h.includes(w)) throw new Error(`should not say ${w}`) }
const noop = () => {}
const listOf = (ctx, props = {}) => html(<PassList ctx={ctx} filter={{ ...ANY, ...props.filter }} onFilter={noop} onCompare={noop} start={props.start} />)

export default async function checks(check) {
  const { ctxOf, passes, T0 } = D

  check('opd passes: lengths read in at most four figures', () => {
    is([0, 0.04, 0.42, 5.55, 310, 999.7, 2310, 59960, 64000, 3725000].map(P.durText), ['0 ms', '0.1 ms', '0.4 ms', '5.6 ms', '310 ms', '1.00 s', '2.31 s', '1 m 00 s', '1 m 04 s', '1 h 02 m'], 'lengths')
    is(P.durText(-1), '', 'not known')
    return 'ok'
  })

  check('opd passes: quiet passes fold until something happens, and are counted as passes', () => {
    const rows = P.foldPasses(passes)
    is(rows.map((r) => r.n), [1, 9, 1, 1, 1, 1, 1, 22], 'rows')
    is(P.whyText(rows[1]), 'Resync, every 5 s (×9)', 'why of a fold')
    is(P.foldedNote(rows), '31 quiet passes folded into 2 rows.', 'note')
    is(P.countsOf(passes), { all: 37, changes: 4, errors: 1, quiet: 32 }, 'counts')
    is(P.foldPasses(passes, { all: true }).length, passes.length, 'every pass')
    // A newer quiet pass joins the row and the row keeps its name, so it stays open.
    const more = P.foldPasses([passes[0], { ...passes[1], id: 'new', start: passes[1].start + 1 }, ...passes.slice(1)])
    is([more[1].key, more[1].n], [rows[1].key, 10], 'a fold that grew')
    // Two clusters whose quiet passes take turns are two rows, not one for each pass.
    const two = passes.slice(1, 10).flatMap((p) => [p, { ...p, id: `${p.id}b`, object: 'default/other', start: p.start - 1 }])
    is(P.foldPasses(two).map((r) => r.n), [9, 9], 'two clusters')
    return 'ok'
  })

  check('opd passes: a row the server folded and the same passes one by one are not counted twice', () => {
    const q = passes.slice(1, 10)
    const fold = { ...q[0], fold: 9, foldFrom: q[8].start, foldIds: q.map((p) => p.id) }
    is(P.countsOf(P.mergePasses([fold], q)).all, 9, 'all of them')
    is(P.countsOf(P.mergePasses([fold], q.slice(0, 3))).all, 9, 'some of them')
    is(P.countsOf(P.mergePasses([fold], [{ ...q[0], id: 'later', start: q[0].start + 5000 }])).all, 10, 'a newer one')
    is(P.foldPasses(P.mergePasses([fold], q.slice(0, 3))).map((r) => r.n), [9], 'one row')
    is(P.countsOf(P.mergePasses([{ ...fold, fold: 1500 }], q.slice(0, 3))).all, 1500, 'more than the server names')
    const v = reduceMessage({ passes: q }, { type: 'passes', gone: [q[0].id] })
    is(v.passes.length, 8, 'a pass that a traced one replaced leaves')
    is(P.idsMissing(P.foldPasses(P.mergePasses([fold], q.slice(0, 3)))[0]), q.slice(3).map((p) => p.id), 'the ones to ask for')
    return 'ok'
  })

  check('opd passes: while the list is read nothing moves, and newer passes are counted', () => {
    const held = passes.slice(3)
    const ended = { ...held[8], did: 'Changed later' }
    const latest = passes.map((p) => (p.id === ended.id ? ended : p))
    const r = P.holdList(held, latest)
    is(r.passes.map((p) => p.id), held.map((p) => p.id), 'the order')
    is(r.passes[8].did, 'Changed later', 'a row that is there is brought up to date')
    is([P.waitingCount(r.waiting, {}), P.waitingCount(r.waiting, { class: 'changes' })], [3, 1], 'waiting')
    is(P.holdList(null, latest).passes.length, latest.length, 'not held')
    const older = P.holdList(passes.slice(0, 5), passes)
    is([older.passes.length, older.waiting.length], [passes.length, 0], 'older passes go under it')
    has(listOf(ctxOf(), { start: { held } }), '3 new passes')
    hasNot(listOf(ctxOf()), 'new passes</button>')
    return 'ok'
  })

  check('opd passes: one scale, said in words, that one long wait does not flatten', () => {
    is(P.scaleOf(passes), 5000, 'scale')
    is(P.barOf(65020, 5000), { w: 100, over: true }, 'past the end')
    is([P.scaleOf(passes, 10000), P.scaleOf(passes, 60000), P.scaleOf(passes, 500)], [10000, 5000, 5000], 'it grows at once and shrinks late')
    has(listOf(ctxOf()), 'A full bar is 5 s', '› 1 m 05 s', 'Longer than the 5 s a full bar stands for')
    return 'ok'
  })

  check('opd passes: the list says when, what, why and how that is known', () => {
    const h = listOf(ctxOf())
    has(h, 'Pod odpxc-pxc-2 changed', 'or 1 other', '>inferred<', '>read<', 'rolling restart began', '2.31 s', 'Resync, every 5 s (×9)', 'aria-label="Failed"', 'Show every pass', 'again after 5 s', 'Every controller', 'Every object')
    has(h, 'aria-pressed="true"', '37</span>', '32</span>')
    hasNot(h, '—')
    const f = listOf(ctxOf(), { filter: { class: 'errors' } })
    has(f, 'i/o timeout'); hasNot(f, 'rolling restart')
    has(listOf(ctxOf(), { filter: { controller: 'pxcrestore-controller' } }), 'No pass here goes with these filters')
    has(listOf(ctxOf(), { start: { open: [P.foldPasses(passes)[1].key] } }), 'The 9 passes of this row')
    const byError = P.filterPasses(passes, { error: P.errorKey('reconcile users: manage sys users: handle monitor user: dial tcp 10.42.2.9:33062: i/o timeout') })
    is(byError.length, 1, 'the same error from another address')
    return h
  })

  check('opd passes: two are picked to compare, of one controller over one object', () => {
    const [a, , , , , , , , , , b, backup] = passes
    is(P.pickPass(P.pickPass(P.pickPass([], a.id), b.id), 'x'), [b.id, 'x'], 'a third one')
    is(P.pickPass([a.id], a.id), [], 'dropped')
    is([!!P.whyNotCompare(a, b), !!P.whyNotCompare(a, backup)], [false, true], 'which can be')
    is(P.orderPair(a, b)[0].id, b.id, 'the older one first')
    has(listOf(ctxOf(), { start: { picked: [a.id] } }), 'Pick another one to compare it with')
    has(listOf(ctxOf(), { start: { picked: [a.id, b.id] } }), 'Compare the two')
    is([P.moveRow('ArrowDown', 0, 8), P.moveRow('ArrowDown', 7, 8), P.moveRow('End', 2, 8), P.moveRow('x', 2, 8), P.moveRow('j', 0, 0)], [1, 7, 7, -1, -1], 'the keys')
    return 'ok'
  })

  check('opd passes: the tiles say what is not known instead of 0', () => {
    const t = Object.fromEntries(P.tilesOf({ tiles: D.tiles, errors: D.errors, passes, state: { stoppedMs: 42000 }, now: T0 }).map((x) => [x.id, x]))
    is([t.rate.value, t.rate.hint], ['13', '12 pxc · 1.2 pxcbackup'], 'rate')
    is([t.errors.value, t.errors.hint, t.stopped.value, t.slow.value], ['3', 'handle monitor user: i/o timeout', '42 s', '?'], 'the others')
    const none = Object.fromEntries(P.tilesOf({ metrics: false, now: T0 }).map((x) => [x.id, x]))
    is([none.rate.value, none.queue.value, none.errors.value], ['?', '?', '0'], 'no metrics')
    const s = P.stepStats(D.traced)
    is(P.tilesOf({ stats: s, now: T0 }).find((x) => x.id === 'slow').hint, 'Smart update', 'the slowest step')
    const h = html(<Tiles ctx={ctxOf()} now={T0} onFilter={noop} />)
    has(h, 'Passes a minute', 'Show the passes that failed', 'this session')
    return h
  })

  check('opd passes: what a step costs comes from traced passes no stop fell into', () => {
    const s = P.stepStats([...D.traced, { ...D.traced[0], id: 'halted', stopped: true, durMs: 90000 }], 'pxc-controller')
    is(s.n, 3, 'passes')
    const smart = P.statOf(s, D.controllers[0].steps[4])
    is([smart.p95, Math.round(smart.share * 100), smart.n], [1210, 52, 3], 'smart update')
    is(P.wantPasses([...D.traced, ...passes], new Map([[D.traced[0].id, 1]])), [D.traced[1].id, D.traced[2].id], 'which to read')
    return 'ok'
  })

  check('opd passes: the map in Watch is the list, with the reason of a step that is not there', () => {
    const h = html(<MapPanel ctx={ctxOf()} />)
    has(h, 'Reconcile map · PerconaXtraDBCluster', 'Smart update', 'Which pod restarts next', 'Not in this build: no function of this name in 1.20.0', 'Start Trace', 'high: one pass can read dozens', 'Every step above')
    hasNot(h, 'you are here', 'p95')
    has(html(<MapPanel ctx={ctxOf()} open />), 'from the source', 'handleRootUser')
    return h
  })

  check('opd passes: one press goes from no marker to trace, to stop, to none', () => {
    const s = D.controllers[0].steps[4]
    const one = P.cycleMark([], s)
    is([one.cmd, one.args.set[0].kind, one.args.set[0].id, one.args.set[0].step, one.args.set[0].group], ['markers', 'trace', `fn:${s.func}`, 'smart', undefined], 'first')
    const two = P.cycleMark([{ ...one.args.set[0], object: 'default/odpxc' }], s)
    is([two.args.set[0].kind, two.args.set[0].object], ['stop', 'default/odpxc'], 'second keeps its rule')
    is(P.cycleMark([two.args.set[0]], s), { cmd: 'unmark', args: { ids: [`fn:${s.func}`] }, next: 'none' }, 'third')
    const markers = [{ ...one.args.set[0], verified: true, hits: 4 }, { id: 'x', kind: 'stop', func: D.controllers[0].steps[1].func, verified: false, message: 'could not find function' }]
    const h = html(<MapPanel ctx={ctxOf({ state: { status: 'running', level: 'trace', markers, groups: { api: true }, trace: { hits: 124, pausedUs: 3100, sharePct: 0.3, budgetPct: 2 } } })} stats={P.stepStats(D.traced)} />)
    has(h, '◇', 'Reached 4 times', 'Not armed: could not find function', 'border-dashed', '1.21 s', '52 % of a pass', 'Paused the operator for 3.1 ms in all, over 124 hits: 0.3 % of the last five minutes', 'they pass 2 %')
    return h
  })

  check('opd passes: stopped, the map says what is done, where it stands and what is to come', () => {
    const at = P.placesOf(D.controllers[0].steps, D.card)
    is(['defaults', 'users', 'tls', 'deploy', 'smart', 'applyNWait', 'waitPXCSynced', 'status'].map((k) => at.get(k)), ['done', 'done', 'passed', 'done', 'here', 'here', 'next', 'next'], 'places')
    const h = html(<MapPanel ctx={ctxOf({ state: { status: 'stopped', level: 'step', markers: [], groups: {}, stop: { n: 1, at: T0, pass: D.card } } })} />)
    has(h, 'you are here', 'to come', 'done', 'passed or skipped', 'applyNWait')
    return h
  })

  check('opd passes: the log filters by level and pass, and a line opens to its code', () => {
    is(P.linesOf(D.oplog, { level: 'warn' }).length, 1, 'errors')
    is(P.linesOf(D.oplog, { reconcileID: D.oplog[1].reconcileID }).map((l) => l.msg), ['Password changed, updating user', 'Password updated', 'Internal secrets updated'], 'one pass')
    is(P.linesOf(D.oplog.map((l) => ({ ...l, reconcileID: '' })), { pass: passes[0] && { ...passes[0], reconcileID: '' } }).length, 3, 'a pass by its time')
    is(P.kvText(D.oplog[6]), 'pod=odpxc-pxc-2', 'fields')
    is(P.kvText({ err: 'no pod', kv: [{ name: 'err', value: 'no pod' }, { name: 'pod', value: 'a' }] }), 'pod=a', 'the error once')
    const h = html(<OpLog ctx={ctxOf()} open={P.lineKey(D.oplog[6])} />)
    has(h, 'Every pass', 'apply changes to secondary pod', 'Open the code that wrote it', 'Only this pass', 'Open the pass', '7 lines')
    has(html(<OpLog ctx={ctxOf({ oplog: [] })} embedded />), 'No line yet')
    return h
  })

  check('opd passes: the whole tab, with its loop, its errors and its questions', () => {
    const h = html(<PassesTab ctx={ctxOf()} start={{ recipes: D.recipes }} />)
    has(h, 'something else is fighting over', 'spec.template.metadata.annotations', 'kubectl-annotate', 'Find the code', '×3', 'First ', 'Start from a question', 'Why did the operator restart my pods?', 'watch + snapshot')
    hasNot(h, '—', 'undefined', 'NaN')
    return h
  })

  check('opd passes: every state of having little to show says what it is', () => {
    const tab = (over) => html(<PassesTab ctx={ctxOf({ passes: [], errors: [], loops: [], tiles: null, ...over })} />)
    has(tab({ loading: true }), 'Reading the operator')
    has(tab({}), 'No pass seen yet', 'Make it reconcile')
    has(tab({ error: 'no such cluster' }), 'The passes could not be read', 'no such cluster', 'Try again')
    has(tab({ state: { status: 'stopped', level: 'step' } }), 'no pass begins until it runs again')
    has(tab({ tiles: { sources: { metrics: false, metricsWhy: 'connection refused on :8080' } }, passes }), 'metrics cannot be read', 'connection refused on :8080', 'needs the operator&#x27;s metrics')
    has(tab({ tiles: { sources: { pod: 'restarting', podWhy: 'It restarted 12 s ago.' } } }), 'starting again', 'It restarted 12 s ago.')
    has(tab({ tiles: { sources: { metrics: false, log: false, pod: 'starting', starting: true } } }), 'Reading the operator')
    has(tab({ tiles: { sources: { pod: 'missing' } } }), 'The operator has no pod')
    has(html(<PassesTab ctx={ctxOf({ loops: [{ ...D.loops[0], values: ['a', 'b'] }] })} />), 'back and forth between')
    const only = tab({ target: { ...D.target, level: 'watch', why: 'No debug build' }, passes })
    has(only, 'can only be watched'); hasNot(only, 'Record as well', 'Start Trace', 'Press for')
    return only
  })
}
