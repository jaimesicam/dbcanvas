// Operator debugger: the shell (header, levels, banner, session menu, log, links, hand-offs, the
// session's messages). Run by render.jsx. The passes and log lines are the lab's PXC operator's.
import { renderToString } from 'react-dom/server'
import { opdApi, opdUrl } from '../src/lib/opdApi.js'
import { decodeOpdLink, encodeOpdLink, passThatWrote, readTarget, touchedKeys, touchedText } from '../src/lib/opdLink.js'
import { bannerOf, clock, costText, drivingOf, logMatch, logText, mergePasses, operatorName, queueText, statusOf, whoText } from '../src/lib/opdShell.js'
import { caseBody, delveCoreSteps, operatorCore, operatorPod } from '../src/lib/opdOut.js'
import { returnAddress } from '../src/lib/route.js'
import { LevelSwitch, Status, TargetPicker, Viewers } from '../src/pages/opdebug/Header.jsx'
import Banner from '../src/pages/opdebug/Banner.jsx'
import Empty from '../src/pages/opdebug/Empty.jsx'
import LogPane from '../src/pages/opdebug/LogPane.jsx'
import { OutRows } from '../src/pages/opdebug/OutMenu.jsx'
import { SessionSettings } from '../src/pages/opdebug/SessionMenu.jsx'
import { planFor, shellCommands } from '../src/pages/opdebug/Shell.jsx'
import { reduceMessage } from '../src/pages/opdebug/useSession.js'
import { PodCore } from '../src/components/coredump/PodCore.jsx'
import { Operators } from '../src/pages/OperatorSummary.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}

const NOW = Date.parse('2026-12-23T04:51:18.138Z')
const pxc = { src: 'live:3/f1', stackId: 3, frameId: 'f1', stackName: 'od-pxc', label: 'odpxc-1', operator: 'pxc', operatorVer: '1.20.0', namespace: 'default', cr: 'odpxc', level: 'step',
  controllers: [{ name: 'pxc-controller', label: 'Cluster', kind: 'PerconaXtraDBCluster', main: true, reconcile: 'pxc.(*ReconcilePerconaXtraDBCluster).Reconcile',
    steps: [{ id: 'users', name: 'Users', func: 'pxc.(*ReconcilePerconaXtraDBCluster).reconcileUsers', from: 'curated' }, { id: 'deploy', name: 'Deploy', func: 'pxc.(*ReconcilePerconaXtraDBCluster).deploy', hint: 'writes the StatefulSets', from: 'curated' }] },
  { name: 'pxcbackup-controller', label: 'Backup', kind: 'PerconaXtraDBClusterBackup', reconcile: 'pxcbackup.(*ReconcilePerconaXtraDBClusterBackup).Reconcile', steps: [] }] }
const pg = { ...pxc, src: 'live:9/f2', stackId: 9, frameId: 'f2', stackName: 'plain-pg', label: 'k3d-00', operator: 'cnpg', operatorVer: '1.28.0', cr: 'pg1', level: 'watch', why: 'CloudNativePG can be watched only: DBCanvas has no source of it to build.', controllers: [] }
const me = { id: 'a', name: 'Jaime Sicam', you: true }
const ann = { id: 'b', name: 'Ann' }
const base = { status: 'running', level: 'watch', stops: [], markers: [], viewers: [me], driver: 'a', idleSeconds: 300, stoppedMs: 0, queues: [], halted: [], trace: {} }
const stopped = { ...base, status: 'stopped', level: 'step', resumeAt: NOW + 258000, halted: ['pxc-controller', 'pxcbackup-controller', 'pxcrestore-controller'],
  queues: [{ controller: 'pxcbackup-controller', depth: 1 }, { controller: 'pxc-controller', depth: 1 }, { controller: 'pxcrestore-controller', depth: 0 }],
  stop: { n: 4, at: NOW - 42000, reason: 'marker', pass: { controller: 'pxc-controller', object: 'default/odpxc' }, frames: [{ i: 0, name: 'x', file: 'pkg/controller/pxc/upgrade.go', line: 209, own: true }] } }
const log = [{ at: NOW - 5000, kind: 'info', text: 'attached', by: 'Jaime Sicam' }, { at: NOW - 4000, kind: 'output', text: 'API server listening at: [::]:40000' }, { at: NOW, kind: 'error', text: 'the marker could not be placed', by: 'Ann' }]
const ctx = { src: pxc.src, target: pxc, state: stopped, driving: true, send: noop, api: opdApi(pxc.src), notify: noop, log, oplog: [], tab: 'step', pass: '', stopN: 0, snapshotId: '' }

const checks = [
  ['the address is read back as it was written', () => {
    const at = { src: 'live:3/f 1', tab: 'step', stop: 4, at: 1798009382140, frame: 2, file: 'mod:sigs.k8s.io/controller-runtime@v0.21.0/pkg/client/client.go', line: 209 }
    const a = encodeOpdLink(at)
    has(a, '#diagnose/k8s-debugger?src=live:3/f%201&tab=step', 'client.go&line=209')
    same(decodeOpdLink(a), { src: 'live:3/f 1', file: at.file, stop: 4, line: 209, at: 1798009382140, frame: 2, tab: 'step' })
    same(encodeOpdLink({ src: 'live:3/f1', tab: 'passes' }), '#diagnose/k8s-debugger?src=live:3/f1', 'the tab it opens on is not said')
    same(decodeOpdLink('#diagnose/k8s-debugger?stack=3&frame=f1&file=a.go&line=7'), { src: 'live:3/f1', file: 'a.go', line: 7, tab: 'step' }, 'by stack and frame')
    same(decodeOpdLink('#diagnose/k8s-debugger?src=live:3/f1&snapshot=s1').tab, 'goroutines')
    same(decodeOpdLink('#diagnose/k8s-debugger?src=live:3/f1&stop=1&at=1798009382140'), { src: 'live:3/f1', stop: 1, at: 1798009382140, tab: 'step' }, 'a stop of a certain time')
    same(decodeOpdLink('#diagnose/k8s?c=live:3/f1'), null, 'another page')
    same(decodeOpdLink('#diagnose/k8s-debugger?src=%E0%A4%A&tab=nothing'), { src: '%E0%A4%A', tab: '' }, 'a broken one')
    same(returnAddress('operator-debugger', a), a, 'the page is come back to where it was')
    return a
  }],
  ['what other pages leave for it, the old forms too', () => {
    same(readTarget('3/f1').src, 'live:3/f1'); same(readTarget('kc:2').src, 'kc:2')
    const o = readTarget(JSON.stringify({ target: '3/f1', object: { kind: 'StatefulSet', ns: 'default', name: 'odpxc-pxc' }, at: NOW, by: 'percona-xtradb-cluster-operator' }))
    same([o.src, o.object.name, o.at, o.by], ['live:3/f1', 'odpxc-pxc', NOW, 'percona-xtradb-cluster-operator'])
    same([readTarget('{"target":"3/f1","file":"a.go","line":9}').line, readTarget('{"log":"get pod list","operator":"pxc"}').operator], [9, 'pxc'])
    same([readTarget(''), readTarget('{oops'), readTarget('nonsense')], [null, null, null])
  }],
  ['the pass behind a change', () => {
    const sts = { kind: 'StatefulSet', ns: 'default', name: 'odpxc-pxc' }
    const p = (id, start, more) => ({ id, start, durMs: 800, object: 'default/odpxc', kind: 'PerconaXtraDBCluster', class: 'quiet', did: 'No change', ...more })
    const list = [p('c', NOW + 2000), p('b', NOW), p('a', NOW - 1000)]
    same(passThatWrote(list, sts, NOW + 500).how, 'near', 'none says so')
    const traced = p('a', NOW - 1000, { calls: [{ verb: 'Get', kind: 'StatefulSet', name: 'odpxc-pxc' }, { verb: 'Update', kind: 'StatefulSet', ns: 'default', name: 'odpxc-pxc' }] })
    same([passThatWrote([list[1], traced], sts, NOW + 500).pass.id, passThatWrote([list[1], traced], sts, NOW + 500).how], ['a', 'traced'])
    const said = p('b', NOW, { class: 'changes', did: 'Updated StatefulSet odpxc-pxc' })
    same(passThatWrote([said], sts, NOW + 900).how, 'said'); same(passThatWrote([said], { ...sts, name: 'odpxc' }, NOW + 900).how, 'near', 'not a part of a name')
    same(passThatWrote(list, sts, NOW + 60000), null, 'too late'); same(passThatWrote(null, sts, NOW), null)
  }],
  ['the code an object is handled by, from the reconcile map', () => {
    same(planFor({ kind: 'PerconaXtraDBClusterBackup', name: 'b1' }, pxc.controllers).preset.func, 'pxcbackup.(*ReconcilePerconaXtraDBClusterBackup).Reconcile')
    same(planFor({ kind: 'StatefulSet', name: 'odpxc-pxc' }, pxc.controllers).preset.label, 'deploy'); same(planFor({ kind: 'Pod', name: 'x' }, []), null)
  }],
  ['the status, with its clock', () => {
    const t = (s, conn = 'open') => { const x = statusOf(s, conn, NOW); return `${x.text}|${x.more}` }
    same(t(stopped), 'stopped 0:42|at a marker, upgrade.go:209'); same(t(base), 'running|never stopped this session')
    same(t({ ...base, stoppedMs: 72000, stops: [{}, {}, {}] }), 'running|stopped 3 times, 1:12 in all this session')
    same(t({ ...base, status: 'detached' }), 'running|never stopped this session'); same(t({ ...base, status: 'detached', detail: 'connection refused' }), 'debugger not attached|connection refused'); same(t(base, 'reconnecting'), 'connection lost|connecting again')
    same([clock(3661000), clock(-5), costText(3100), costText(400000), costText(75e6)], ['1:01:01', '0:00', '3.1 ms', '400 ms', '1:15'])
    return html(<Status state={stopped} conn="open" now={NOW} />)
  }],
  ['the banner of a stop: what is held up, the countdown, the ways to leave', () => {
    const s = html(<Banner state={stopped} target={pxc} level="step" now={NOW} />)
    has(s, 'Nothing is being managed while it is stopped:', '3 controllers halted', '2 changes waiting (pxcbackup-controller 1, pxc-controller 1)', 'Runs on by itself in 4:18.', '+5 min', 'Finish this pass, then run', 'aria-valuenow="14"')
    const never = bannerOf({ ...stopped, resumeAt: 0, idleSeconds: 0, stop: { ...stopped.stop, pass: null } }, pxc, NOW)
    same([never.back, never.left, never.acts], ['It stays stopped until somebody continues it.', null, ['continue']])
    same(queueText([]), 'no change waiting yet')
    has(html(<Banner state={stopped} target={pxc} level="step" now={NOW} driving={false} />), 'disabled=""', 'Take over to give commands')
    return s
  }],
  ['the banner of every other level says what it costs', () => {
    const b = (s, t = pxc) => { const x = bannerOf({ ...base, ...s }, t, NOW); return `${x.title} ${x.text}` }
    has(b({}), 'Watch touches nothing.', 'Only Step stops it'); has(b({}, pg), 'no source of it to build'); same(bannerOf(base, { ...pg, canMake: true }, NOW).acts, ['make'])
    const marks = [{ kind: 'trace', verified: true }, { kind: 'trace', verified: true }, { kind: 'stop', verified: false }]
    has(b({ level: 'trace', markers: marks, trace: { on: true, pausedUs: 3100, hits: 214, sharePct: 0.31, budgetPct: 2 } }), 'Paused 3.1 ms in total by 2 markers.', '214 hits, 0.31 % of the last five minutes', 'debug build')
    has(b({ level: 'trace', trace: { tripped: 'markers on Get held it 2.4 % of the time', sharePct: 2.4, budgetPct: 2 } }), 'Markers were taken out', 'markers on Get held it')
    has(b({ status: 'detached', detail: 'connection refused' }), 'The debugger is not attached: connection refused. The passes'); has(b({ saved: 3 }), '3 markers saved, armed at Trace or Step')
    has(b({ level: 'step', markers: marks }), 'It stops at the marker', '1 could not be placed'); has(b({ level: 'step', status: 'detached', saved: 3 }), '3 markers saved, armed when it is attached')
    same(bannerOf(null, pxc, NOW), null)
  }],
  ['the operators to pick from say what can be done with each', () => {
    has(html(<TargetPicker targets={[pxc, pg]} value={pxc.src} onChange={noop} />), 'od-pxc · odpxc-1 · PXC operator 1.20.0')
    same(operatorName(pg), 'CloudNativePG 1.28.0')
    const s = html(<LevelSwitch level="watch" target={pg} onChange={noop} />)
    same((s.match(/disabled=""/g) || []).length, 2, 'Trace and Step'); has(s, 'has no source of it to build', 'aria-checked="true"')
    return s
  }],
  ['who drives', () => {
    const two = { ...stopped, viewers: [{ ...me }, ann], driver: 'b' }
    same([whoText(two), drivingOf(two), drivingOf(stopped), drivingOf({ ...two, driver: '' }), drivingOf(null)], ['Driving: Ann · 1 watching', false, true, true, true])
    has(html(<Viewers state={two} onTake={noop} />), 'Take over'); not(html(<Viewers state={{ ...two, driver: 'a' }} onTake={noop} />), 'Take over')
    same(html(<Viewers state={stopped} onTake={noop} />), '', 'alone, nothing is said')
  }],
  ['the session menu holds what the Evaluate panel used to', () => {
    const s = html(<SessionSettings ctx={{ ...ctx, state: { ...stopped, idleSeconds: 420, skip: ['errors.Wrap*'], trace: { budgetPct: 3 } } }} />)
    has(s, 'Run on by itself', 'after 7 minutes', 'Allow function calls', 'Stop on a panic', 'Stop when a pass returns an error', 'Snapshot of a long pass', '3 % of the time', 'Step into skips 1', 'Detach', 'Report of this session')
    has(html(<SessionSettings ctx={{ ...ctx, driving: false }} />), '<fieldset disabled=""', 'Somebody else drives'); not(html(<SessionSettings ctx={{ ...ctx, target: pg }} />), 'Detach')
    return s
  }],
  ['the session log, filtered and copied', () => {
    same([logMatch(log, 'ann marker', 'all').length, logMatch(log, '', 'session').length, logMatch(log, '', 'problems').length], [1, 2, 1])
    same(logText(log.slice(0, 1), () => '04:51'), '04:51  Jaime Sicam: attached')
    has(html(<LogPane ctx={ctx} prefs={{ open: true, height: 200, which: 'session' }} />), 'API server listening', 'error </span>', 'Copy')
    const s = html(<LogPane ctx={ctx} prefs={{ open: false, height: 200, which: 'session' }} />); has(s, 'Ann: the marker could not be placed'); not(s, 'API server')
    has(html(<LogPane ctx={{ ...ctx, oplog: [{ at: 1, level: 'error', msg: 'Reconciler error', err: 'no pod' }] }} prefs={{ open: false, height: 200, which: 'operator' }} />), 'Reconciler error: no pod')
    return s
  }],
  ['nothing to step: what runs, each with its way on', () => {
    const s = html(<Empty targets={[pg, { ...pxc, level: 'watch', canMake: true }]} onWatch={noop} onReload={noop} />)
    has(s, 'Operators running without a debug build', 'plain-pg', 'CloudNativePG can be watched only', 'Make debuggable', 'New debuggable stack'); same((s.match(/Make debuggable/g) || []).length, 1, 'only where it can be')
    has(html(<Empty targets={[]} error="not built yet" />), 'not built yet', 'Try again', 'Start a new one'); not(html(<Empty targets={[]} error="not built yet" />), 'No operator is running'); has(html(<Empty targets={[]} />), 'No operator is running')
    return s
  }],
  ['the pushes of the session', () => {
    const p = (id, start, did) => ({ id, start, did })
    let v = { state: null, log: [], oplog: [], passes: [p('1', 10, 'x')], tiles: null, errors: [], loops: [], controllers: [] }
    // Who joins gets every line of the operator's log, and a line that also comes with the next push once.
    const l = (n) => ({ at: n, raw: `line ${n}`, msg: 'x' })
    const joined = [{ type: 'oplog', all: true, lines: [l(1), l(2)] }, { type: 'oplog', lines: [l(2), l(3)] }, { type: 'oplog', lines: [l(3)] }].reduce(reduceMessage, { oplog: [l(0)] })
    same(joined.oplog.map((x) => x.at), [1, 2, 3, 3])
    for (const m of [{ type: 'state', state: base }, { type: 'log', line: log[0] }, { type: 'pass', pass: p('2', 20) }, { type: 'pass', pass: p('1', 10, 'y') }, { type: 'passes', tiles: { perMin: 60 }, loops: null }, { type: 'oplog', lines: [{ msg: 'a' }, { msg: 'b' }] }, { type: 'other' }]) v = reduceMessage(v, m)
    same([v.state.status, v.log.length, v.passes.map((x) => x.id + (x.did || '')), v.tiles, v.loops, v.oplog.length], ['running', 1, ['2', '1y'], { perMin: 60 }, [], 2])
    same(reduceMessage(v, { type: 'queues', queues: [{ controller: 'pxc', depth: 1 }] }).state.queues, [{ controller: 'pxc', depth: 1 }])
    same(mergePasses([p('a', 1)], Array.from({ length: 9 }, (_, i) => p(`n${i}`, i + 2)), 5).length, 5)
  }],
  ['what the operator touched, on the board of Kubernetes States', () => {
    const board = [{ key: 'u1', kind: 'Pod', namespace: 'default', name: 'a' }, { key: 'u2', kind: 'Service', namespace: 'default', name: 'a' }, { key: 'u3', kind: 'Pod', namespace: 'default', name: 'b', gone: true }]
    same([...touchedKeys(board, [{ kind: 'Pod', ns: 'default', name: 'a', wrote: true }, { kind: 'Pod', ns: 'default', name: 'b' }])], ['u1'])
    same([touchedKeys(board, []), touchedKeys(board, [{ kind: 'Pod', ns: 'x', name: 'a' }])], [null, null])
    same([touchedText(1, true), touchedText(2, false)], ['1 lit: the operator read or wrote it before it stopped', '2 lit: the operator read or wrote them just now'])
  }],
  ['the routes', () => {
    same(opdUrl('passes', { src: 'live:3/f1', all: true, class: '', n: 0 }), '/api/opdebug/passes?src=live%3A3%2Ff1&all=1&n=0')
  }],
  ['what the palette offers is what can be done now', () => {
    const ids = (o) => shellCommands(o).map((c) => c.id)
    const at = ids({ level: 'step', tab: 'step', canStep: true, status: 'stopped', pass: true })
    for (const x of ['continue', 'finish', 'more', 'snapshot', 'level-watch', 'tab-passes', 'detach']) if (!at.includes(x)) throw new Error(x)
    for (const x of ['pause', 'take', 'level-step', 'tab-step', 'attach']) if (at.includes(x)) throw new Error(x)
    same(ids({ canMake: true, status: 'watching' }).filter((x) => /level|snapshot|attach|make/.test(x)), ['make'], 'watch only')
    same(ids({ level: 'step', canStep: true, status: 'stopped', driving: false }).includes('take'), true)
    if (at.some((x) => x.includes(':'))) throw new Error('a colon would break the palette’s ids')
  }],
  ['the ways out', () => {
    const board = { objects: [{ kind: 'Pod', namespace: 'default', name: 'odpxc-pxc-0', tone: 'ok', containers: [] },
      { kind: 'Pod', namespace: 'default', name: 'percona-xtradb-cluster-operator-6f5b8f858f-9hwzh', tone: 'ok', containers: [{ name: 'percona-xtradb-cluster-operator' }, { name: 'dbcanvas-debug-watchdog' }] }] }
    const pod = operatorPod(board, pxc)
    const core = operatorCore(pod, pxc)
    same([core.container, core.delve, core.engine, operatorPod({ objects: [] }, pxc), operatorPod(board, pg)], ['percona-xtradb-cluster-operator', true, 'any', null, null])
    has(delveCoreSteps(core)[0].text, 'dump /tmp/operator.core\\nexit -c\\n', 'echo y | /dbcanvas-debug/dlv connect 127.0.0.1:40000 --init /tmp/core.dlv'); has(delveCoreSteps(core)[2].text, '/dbcanvas-debug/percona-xtradb-cluster-operator >')
    const s = html(<PodCore pod={core} />); has(s, '1. Have the debugger write the core', '5. Open it here'); not(s, 'Download the kit')
    has(html(<PodCore pod={operatorCore(pod, { ...pxc, level: 'watch' })} />), '1. Download the kit', 'pgrep -o -x percona-xtradb-')
    same([caseBody({ ...ctx }), caseBody({ tab: 'passes', pass: 'p1' }), caseBody({ tab: 'effects', pass: '' })], [{ what: 'stop 4', body: { stop: 4 } }, { what: 'this pass', body: { ids: ['p1'] } }, null])
    has(html(<OutRows ctx={ctx} />), 'Packets: record the operator', 'Add stop 4 to an investigation', 'This stop to the Scratchboard', 'The cluster it manages')
    has(html(<Operators operators={[{ namespace: 'default', pod: 'op', kind: 'pxc', lines: 3, errors: 1, groups: [{ level: 'error', count: 3, message: 'get pod list: timeout' }] }]} />), 'Find the code')
    return s
  }],
]
export default async function run(check) { for (const [name, fn] of checks) check(`operator debugger shell: ${name}`, () => fn() || 'ok') }
