// Operator Summary: the page itself (address, chips, keyboard, header, Overview, one problem, a healthy
// capture, hand-offs). Run by render.jsx on a report made by hand (ops-report.js).
import { renderToString } from 'react-dom/server'
import { opsApi, opsUrl } from '../src/lib/opsApi.js'
import { opsCommands, opsKey, opsShortcuts } from '../src/lib/opsKeys.js'
import { NOWHERE, TABS, decodeOpsLink, encodeOpsLink, objOf, readOpen } from '../src/lib/opsLink.js'
import { ago, asksText, clusterText, commandsOf, matcher, shownProblems, sinceText, whole, zoned } from '../src/lib/opsShell.js'
import { objectHandoffs } from '../src/lib/k8sHandoff.js'
import { notifDump } from '../src/lib/notifApi.js'
import { hashPage, returnAddress } from '../src/lib/route.js'
import { fmtDate, fmtDateTime, fmtShort, fmtTime, setTimeZoneMode, timeHover } from '../src/lib/time.js'
import Chips, { chipChoices } from '../src/pages/opsum/Chips.jsx'
import Header, { CaptureMenu, ClusterRows, TabRow, zoneWord } from '../src/pages/opsum/Header.jsx'
import Evidence from '../src/pages/opsum/Evidence.jsx'
import Overview from '../src/pages/opsum/Overview.jsx'
import ProblemView from '../src/pages/opsum/ProblemView.jsx'
import { ReadingView } from '../src/pages/opsum/Reading.jsx'
import Shell from '../src/pages/opsum/Shell.jsx'
import { Excerpt, Loaded, Tone } from '../src/pages/opsum/bits.jsx'
import { AT, healthy, report } from './ops-report.js'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}
const utc = (fn) => () => { setTimeZoneMode('utc'); try { return fn() } finally { setTimeZoneMode('local') } }

const NONE = { ns: '', node: '', pod: '', severity: '' }
const fmt = { dateTime: fmtDateTime, time: fmtTime, short: fmtShort, date: fmtDate, hover: timeHover, inZone: (t) => zoned(t, AT), ago: (ms) => ago(ms, AT) }
const calls = ['setCluster', 'setTab', 'setFilter', 'clearFilters', 'openObject', 'openFile', 'closeDrawer', 'openProblem', 'setStep', 'openTime', 'openStates', 'openCapture', 'openCaptures', 'openCompare', 'openCopy', 'openLogs', 'openDebugger', 'copy', 'copyNote', 'notify', 'setSelected', 'reload']
export const ctxOf = (r = report, more = {}) => {
  const filters = { ...NONE, ...more.filters }
  return { ...Object.fromEntries(calls.map((c) => [c, noop])), src: r.src, dump: 12, report: r, api: opsApi(r.src, r.cluster), reads: 0, me: 'Jaime', fmt, cluster: r.cluster, tab: 'overview', problem: null, step: 0, time: 0, selected: '', ...more, filters, matches: matcher(r, filters) }
}

const checks = [
  ['the address is read back as it was written, and Back finds the page', () => {
    const at = { ...NOWHERE, src: 'dump:12', cluster: 'pxc/PerconaXtraDBCluster/cluster1', tab: 'objects', problem: 'oom-1', step: 2, obj: { kind: 'Pod', ns: 'pxc', name: 'cluster1-pxc-1', container: 'pxc' }, file: 'pxc/pods.yaml', line: 2340, at: 1798009382140, vs: 'dump:13', ns: 'pxc', node: 'node a', pod: 'p', severity: 'critical' }
    const a = encodeOpsLink(at)
    same(decodeOpsLink(a), at); has(a, 'src=dump:12&cluster=pxc/PerconaXtraDBCluster/cluster1', 'file=pxc/pods.yaml&line=2340', 'node=node%20a')
    same(encodeOpsLink({ src: 'dump:12' }), '#diagnose/k8s-dump?src=dump:12'); same(encodeOpsLink(), '#diagnose/k8s-dump?captures'); same(decodeOpsLink('#diagnose/k8s-dump?captures'), NOWHERE)
    same([decodeOpsLink('#diagnose/k8s-dump'), decodeOpsLink('#diagnose/k8s-debugger?src=live:3/f1'), decodeOpsLink('#diagnose/k8s-dump?src=nonsense')], [null, null, null])
    same(decodeOpsLink('#diagnose/k8s-dump?src=12&at=5').tab, 'timeline', 'a moment'); same(decodeOpsLink('#diagnose/k8s-dump?src=12&vs=ask').vs, 'ask'); same(decodeOpsLink('#diagnose/k8s-dump?src=dump:12&tab=nothing&o=%E0%A4%A').tab, 'overview', 'a broken one')
    same(objOf('Node//node-a'), { kind: 'Node', name: 'node-a' })
    same([hashPage(a), returnAddress('operator-summary', a)], ['operator-summary', a])
    return a
  }],
  ['what other pages leave for it', () => {
    same(readOpen('12').src, 'dump:12'); same(readOpen('{"id":12,"obj":{"kind":"Pod","ns":"a","name":"b"}}').obj.name, 'b')
    const p = readOpen('{"id":12,"problem":"x","tab":"files","file":"a","line":3}'); same([p.problem, p.tab, p.file, p.line], ['x', 'files', 'a', 3])
    same([readOpen(''), readOpen('{oops'), readOpen('x')], [null, null, null])
    same([notifDump({ jobId: 'dump:12' }), notifDump({ jobId: 'abc' }), notifDump({})], [12, 0, 0])
    const list = objectHandoffs({ kind: 'Pod', namespace: 'a', name: 'b' }, { kind: 'dump', captureId: 12 }); has(JSON.stringify(list), 'Operator Summary: this object')
    not(JSON.stringify(objectHandoffs({ kind: 'Pod', name: 'b' }, { kind: 'live' })), 'Operator Summary')
  }],
  ['the calls carry the capture and the cluster', () => {
    same(opsUrl('files', { a: '', b: null, c: 'x y', d: true, e: 0 }), '/api/opsummary/files?c=x%20y&d=1&e=0')
    same(opsApi('dump:1', 'a/b').url('timeline', { window: '1h' }), '/api/opsummary/timeline?src=dump%3A1&cluster=a%2Fb&window=1h')
  }],
  ['the chips narrow every tab: a pod with what it belongs to, a node with its pods', () => {
    const pod = { kind: 'Pod', ns: 'pxc', name: 'cluster1-pxc-1' }, sts = { kind: 'StatefulSet', ns: 'pxc', name: 'cluster1-pxc' }, ha = { kind: 'Pod', ns: 'pxc', name: 'cluster1-haproxy-1' }
    const m = (f) => matcher(report, { ...NONE, ...f })
    const p = m({ pod: 'cluster1-pxc-1' })
    same([p(pod), p(sts), p(ha), p({ kind: 'Node', name: 'node-b' }), p({ kind: 'Node', name: 'node-a' }), p({ kind: 'PersistentVolumeClaim', ns: 'pxc', name: 'datadir-cluster1-pxc-1' }), p(null)], [true, true, false, true, false, true, false])
    const n = m({ node: 'node-b' }); same([n(ha), n(pod), n({ kind: 'Pod', name: 'cluster1-pxc-0' }), n([{ kind: 'Pod', name: 'cluster1-pxc-0' }, pod])], [true, true, false, true])
    const s = m({ ns: 'app' }); same([s(pod), s({ kind: 'Node', name: 'node-a' }), s(undefined)], [false, true, false]); same([m({})(null), m({ severity: 'warning' })(pod, 'critical'), m({ severity: 'warning' })(pod)], [true, false, true])
    same(shownProblems(report, m({ pod: 'cluster1-pxc-1' })).map((x) => x.id), ['oom-cluster1-pxc-1']); same(shownProblems(report, m({ severity: 'warning' })).map((x) => x.id), ['tls'])
    same(chipChoices(report).node, ['node-a', 'node-b'])
    const h = html(<Chips ctx={ctxOf(report, { filters: { pod: 'cluster1-pxc-1' } })} />); has(h, 'Show every pod', 'Show everything', 'every node'); same(html(<Chips ctx={ctxOf({ ...healthy, nodes: [], clusters: [] })} />), '', 'nothing to choose')
    return h
  }],
  ['the keyboard, its list and ⌘K', () => {
    const k = (key, more) => opsKey({ key, ...more })
    same([k('j'), k('k'), k('Enter'), k('e'), k('t'), k('/'), k('c'), k('Escape'), k('x'), k('c', { metaKey: true }), k('?')], ['next', 'prev', 'open', 'evidence', 'timeline', 'search', 'copy', 'back', '', '', ''])
    same(opsShortcuts()[0].area, 'Operator Summary'); same(opsCommands().some((c) => c.id === 'copy'), false); same(opsCommands({ problem: true }).some((c) => c.id === 'copy'), true)
  }],
  ['times are in the zone of the page, the sentences of the server too', utc(() => {
    same(zoned('since 05:12 UTC', AT), 'since 05:12 UTC'); setTimeZoneMode('local')
    const l = (iso) => new Date(iso)
    same(zoned('at 06:05 UTC.', AT), `at ${fmtTime(l('2026-12-22T06:05:00Z'), { seconds: false })}.`)
    same(zoned('last good 19 Dec 02:00 UTC', AT), `last good ${fmtShort(l('2026-12-19T02:00:00Z'))}`); same(zoned('2026-12-19T02:00:07Z', AT), fmtDateTime(l('2026-12-19T02:00:07Z')))
    same(zoned('31 Dec 02:00 UTC', Date.parse('2027-01-02T00:00:00Z')), fmtShort(l('2026-12-31T02:00:00Z'))); same(zoned('no time, 14 times', AT), 'no time, 14 times'); same(zoned('', AT), '')
    setTimeZoneMode('utc')
    same(sinceText(report.problems[1], AT, fmt), 'since 05:12 UTC, still happening at the capture'); same(sinceText(report.problems[2], AT, fmt), 'on 3 Jan 00:00 UTC'); same(sinceText({ since: 0, now: false }, AT, fmt), 'over at the capture')
    same([ago(AT - 65000, AT), ago(AT, AT), ago(AT + 600000, AT), ago(0, AT)], ['65 s before the capture', 'at the capture', '10 min after the capture', '']); same(zoneWord(AT), 'UTC')
  })],
  ['the header: capture, time and zone, collector, coverage, cluster, what can be done', utc(() => {
    const s = html(<Header ctx={ctxOf()} />)
    has(s, 'After the outage', '2026-12-22 06:06:00 UTC', '(UTC)', 'pt-k8s-debug-collector 3.7', '214 files read · 3 pods without logs', 'pxc/cluster1 · 1 of 2 clusters', 'Compare with…', 'Deploy a copy', 'from stack case-lab', 'More about the capture')
    same(clusterText({ ...report, cluster: 'all' }), 'All 2 clusters'); not(html(<Header ctx={ctxOf(healthy)} />), 'aria-haspopup="menu" aria-expanded="false" title="The page is about')
    has(html(<ClusterRows ctx={ctxOf()} onDone={noop} />), 'app/other', 'initializing', 'All 2 clusters together', 'aria-current="true"')
    const m = html(<CaptureMenu ctx={ctxOf()} dumps={[{ id: 12, cluster: 'cluster1' }, { id: 13, cluster: 'zz', note: 'Other one', capturedAt: '2026-12-20T00:00:00Z' }, { id: 14, cluster: 'cluster1', capturedAt: '2026-12-01T00:00:00Z' }]} onDone={noop} />)
    has(m, 'All captures, upload, capture now', '/api/k8sdumps/12/download', 'Its logs in Log Summary', 'Other one'); if (m.indexOf('>cluster1<') > m.indexOf('Other one')) throw new Error('this cluster’s own captures come first')
    return s
  })],
  ['the tabs', () => {
    const s = html(<TabRow ctx={ctxOf()} />)
    for (const [id, label] of TABS) has(s, `id="ops-tab-${id}"`, label)
    has(s, '4<span class="sr-only"> settings to look at'); same((s.match(/aria-selected="true"/g) || []).length, 1)
    return s
  }],
  ['Overview: the account with its links, checks in words, problems with chain and next step, the rest folded', utc(() => {
    const s = html(<Overview ctx={ctxOf()} />)
    has(s, 'What this capture says · Percona Operator', '<b class="font-semibold">two of three members</b>', 'title="Open this problem"', '1 thing this capture cannot tell you', 'failing.', '12 days', 'Problems, most urgent first', 'All 3', 'Critical 2',
      'since 05:12 UTC, still happening at the capture', 'explains 2 findings →', 'Next:</b> Set memory in the custom resource.', 'cluster1-pxc-0 and cluster1-pxc-2 will follow', '1 finding not explained', 'Start-up, folded', 'Primary component of 2.', 'seqno', '1 place where Kubernetes and the database',
      'This capture cannot tell you', 'kubectl get svc,endpointslices', 'Copy as a request for the customer', 'The collector itself failed to read one thing')
    if (s.indexOf('No backup has succeeded') > s.indexOf('is killed for memory, again')) throw new Error('the order of the server is kept')
    not(s, 'Set aside', '14 Dec')
    const f = html(<Overview ctx={ctxOf(report, { filters: { severity: 'warning' } })} />); has(f, '2 other problems hidden', 'TLS expires in 12 days'); not(f, 'Create the Secret.')
    has(html(<Overview ctx={ctxOf(report, { filters: { ns: 'app' } })} />), 'None of the 3 problems passes')
    return s
  })],
  ['a problem set aside is folded, and said', () => {
    const r = { ...report, problems: [{ ...report.problems[0], aside: { reason: 'lab cluster', by: 'Jaime', at: '2026-12-22T07:00:00Z' } }, ...report.problems.slice(1)] }
    const s = html(<Overview ctx={ctxOf(r)} />); has(s, 'Set aside', 'All 2'); not(s, 'data-problem="backup-secret"')
    has(html(<ProblemView ctx={ctxOf(r)} id="backup-secret" />), 'Set aside by Jaime:', 'lab cluster', 'No longer expected')
  }],
  ['a healthy capture is a short page', () => {
    const s = html(<Overview ctx={ctxOf(healthy)} />)
    has(s, 'other is healthy.', 'Healthy', 'Where everything runs', 'What this capture cannot tell you', '1 finding not explained'); not(s, 'most urgent first', 'kubectl get svc')
    if (s.length > html(<Overview ctx={ctxOf()} />).length * 0.7) throw new Error('not short')
    return s
  }],
  ['one problem: steps to click, evidence with the read text marked, what to do, what would settle it', utc(() => {
    const s = html(<ProblemView ctx={ctxOf()} id="oom-cluster1-pxc-1" />)
    has(s, 'problem 2 of 3', 'pxc/cluster1', 'Mark as expected', 'Add to an investigation', 'Copy as a case note', 'Next problem →', 'aria-pressed="true"', 'And next', 'Recorded, 2 files', 'Inferred', 'would settle it and is missing',
      'Evidence for: innodb_buffer_pool_size 3G', 'pxc/configmaps.yaml:118', '>innodb_buffer_pool_size=3G</mark>', 'Show all 3', 'Open the object', 'Open in States', 'Explains 2 findings',
      '1. Set memory in the custom resource.', 'Copy the commands', 'Operator documentation', 'What would settle it', 'A memory leak, not the buffer pool.', 'What it costs: the reason for the last exit', 'not a diagnosis', 'Fixed in 1.21.0', 'case-lab', 'Compare with it', 'Try it here', 'then make this problem happen')
    not(s, 'OOMKilled</mark>')
    has(html(<ProblemView ctx={ctxOf(report, { step: 1 })} id="oom-cluster1-pxc-1" />), '>OOMKilled</mark>', 'Show on the timeline')
    has(html(<ProblemView ctx={ctxOf(report, { step: 2 })} id="oom-cluster1-pxc-1" />), 'by the rule', 'same-config', 'from the steps before it')
    has(html(<Evidence ctx={ctxOf()} p={report.problems[1]} step={0} start />), 'All the evidence', 'Only this step', 'OOMKilled</mark>')
    has(html(<ProblemView ctx={ctxOf()} id="tls" />), 'TLS expires'); has(html(<ProblemView ctx={ctxOf()} id="gone" />), 'not one of the picked cluster', 'Look in every cluster')
    has(html(<ProblemView ctx={ctxOf(healthy)} id="gone" />), 'not in the capture as it is read now')
    same(commandsOf(report.problems[1]).startsWith('# Set memory in the custom resource.\nkubectl'), true)
    return s
  })],
  ['the request for the customer, when the server has not written one', () => {
    has(asksText(report.missing), 'These commands only read:', '1. Services and endpoints. (whether traffic reaches the pods)', '    kubectl get svc'); same(asksText([]), '')
  }],
  ['the small parts: never a colour alone, an excerpt, a tab that loads or fails', () => {
    for (const t of ['good', 'warn', 'bad', 'change', 'done', 'none']) if (!/>[A-Z]/.test(html(<Tone tone={t} />))) throw new Error(`${t} has no word`)
    has(html(<Excerpt lines={[{ n: 7, t: 'a <b> c', mark: '<b>' }]} />), '>7<', '&lt;b&gt;</mark>'); same(html(<Excerpt lines={[]} />), '')
    has(html(<Loaded tab={{ error: 'no such capture', again: noop }}>{() => 'x'}</Loaded>), 'no such capture', 'Try again'); has(html(<Loaded tab={{ loading: true }} what="the files">{() => 'x'}</Loaded>), 'Reading the files…')
    has(html(<ReadingView seconds={9} progress={{ reading: true, percent: 42 }} />), '42 %', 'aria-valuenow="42"', '9 s.'); not(html(<ReadingView seconds={1} />), 'aria-valuenow')
  }],
  ['a report with nothing in it is drawn', () => {
    const r = whole({ src: 'dump:1', name: 'x', capturedAt: AT, clusters: null, problems: [{ id: 'a', title: 'A', severity: 'note', steps: null }], nodes: [{ name: 'n', pods: null }], db: { engine: 'pg', members: null } })
    return html(<><Header ctx={ctxOf(r)} /><TabRow ctx={ctxOf(r)} /><Chips ctx={ctxOf(r)} /><Overview ctx={ctxOf(r)} /><ProblemView ctx={ctxOf(r)} id="a" /></>)
  }],
  ['the page with no capture open', () => { const s = html(<Shell />); has(s, 'Operator Summary', 'pt-k8s-debug-collector'); return s }],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, page: ${name}`, () => fn() || 'ok') }
