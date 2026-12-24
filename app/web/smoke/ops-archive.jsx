// Operator Summary: the captures that are kept, and the ones taken by themselves. Run by render.jsx.
import { renderToString } from 'react-dom/server'
import { count, dumpName, folded, listed, retentionText, runCount, runText, sizeText, spanText, srcOfCluster, uploadDump } from '../src/lib/opsKeep.js'
import CaptureList, { CaptureActions, CaptureRows, DropZone, EditCapture, Said, TrashList } from '../src/pages/opsum/CaptureList.jsx'
import CaptureWhen, { RunForm, WhenBody, WhenForm } from '../src/pages/opsum/CaptureWhen.jsx'
import Retention, { formOf, settingOf } from '../src/pages/opsum/Retention.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}

const D = (id, more) => ({ id, cluster: 'cluster1', operator: 'pxc', capturedAt: `2026-12-2${id % 10}T10:00:00Z`, sizeBytes: id * 1048576, note: '', ...more })
const dumps = [
  D(1, { note: 'Before the failover', caseRef: 'CS0012345', remark: 'The customer restarted a node.', keep: true, uploadedAt: '2026-12-22T00:00:00Z', fileName: 'dump.tar.gz' }),
  D(2, { cluster: 'mongo', operator: 'psmdb', trigger: 'mongo left ready: it says error.', whenId: 3, stackName: 'lab' }),
  D(3, { missing: true, cluster: 'gone' }),
]
const series = [4, 5, 6].map((id) => D(id, { runId: 7, runN: id - 3, trigger: `Series: every 5 minutes, number ${id - 3}` }))
const clusters = [{ stackId: 3, frameId: 'f1', stackName: 'lab', cluster: 'k3d-one', operator: 'pxc' }]
const run = { id: 7, stackId: 3, frameId: 'f1', cluster: 'lab · one', every: 5, n: 3, of: 13, skipped: 1, failed: 0, startedAt: '2026-12-23T10:00:00Z', until: '2026-12-23T11:00:00Z', next: '2026-12-23T10:20:00Z', dumps: series }

const checks = [
  ['search and sort', () => {
    const ids = (o) => listed(dumps, o).map((d) => d.id)
    same(ids(), [3, 2, 1], 'newest'); same(ids({ sort: 'oldest' }), [1, 2, 3], 'oldest'); same(ids({ sort: 'size' }), [3, 2, 1], 'size'); same(ids({ sort: 'case' }), [1, 3, 2], 'case'); same(ids({ sort: 'name' }), [1, 3, 2], 'name')
    same(ids({ q: 'cs0012 FAILOVER' }), [1]); same(ids({ q: 'left ready' }), [2]); same(ids({ q: 'nothing' }), []); same(dumps.map((d) => d.id), [1, 2, 3], 'the list itself is left alone')
  }],
  ['a series is one row, two captures of one are not', () => {
    same(folded(listed([...dumps, ...series])).map((r) => r.run || r.dump.id), [7, 3, 2, 1]); same(folded(series.slice(1)).length, 2)
  }],
  ['sizes, times and settings in words', () => {
    same([0, 900, 1536, 20 * 1048576, 3 * 1024 ** 3].map(sizeText), ['0 B', '900 B', '1.5 KB', '20 MB', '3.0 GB']); same([1, 5, 60, 240, 1440, 10080].map(spanText), ['1 minute', '5 minutes', '1 hour', '4 hours', '1 day', '7 days'])
    same([retentionText(), retentionText({ mode: 'days', days: 1 }), retentionText({ mode: 'size', bytes: 1024 ** 3 })], ['Every capture is kept until somebody deletes it.', 'Captures older than 1 day are removed.', 'The oldest captures are removed when all together take more than 1.0 GB.'])
    same(settingOf(formOf({ mode: 'size', bytes: 2 * 1024 ** 3 })), { mode: 'size', bytes: 2 * 1024 ** 3 }); same(settingOf({ mode: 'days', days: '30' }), { mode: 'days', days: 30 }); same(settingOf(formOf()), { mode: 'all' })
    same([runCount(5, 1), runCount(10, 24), runCount(0, 1)], [13, 145, 0]); same(srcOfCluster(clusters[0]), 'live:3/f1'); same(count(1, 'capture'), '1 capture'); same(dumpName(D(9, { cluster: '', fileName: 'a.gz' })), 'a.gz')
    same(runText(run), 'Every 5 minutes: 3 of 13 taken, 1 left out.'); same(runText({ ...run, endedAt: 'x', endWhy: 'its stack is gone', failed: 2, skipped: 0 }), 'Every 5 minutes: 3 captures taken, 2 failed. It ended because its stack is gone.')
  }],
  ['the rows say what each is and what took it', () => {
    const s = html(<CaptureRows dumps={[...dumps, ...series]} current={2} onOpen={noop} onCompare={noop} onRemove={noop} onEdit={noop} />)
    has(s, 'Before the failover', 'CS0012345', 'Kept for good', 'uploaded as dump.tar.gz', 'The customer restarted a node.', 'Open now', 'Taken by itself: ', 'mongo left ready: it says error.', 'psmdb operator', 'Its file is not on this server any more', 'Series of 3 captures', '6 captures', 'aria-label="Open Before the failover"', 'aria-label="More for mongo"')
    not(s, 'number 2', 'aria-label="Open gone"')
    has(html(<CaptureRows dumps={series} start={{ opened: [7] }} />), 'Series: every 5 minutes, number 2')
    has(html(<CaptureRows dumps={dumps} start={{ first: dumps[0] }} onCompare={noop} />), 'Pick the capture to compare', 'Compare with this')
    has(html(<CaptureRows dumps={dumps} start={{ q: 'zzz' }} />), 'No capture has all of these words', '0 of 3 captures'); has(html(<CaptureRows dumps={[]} />), 'No capture is kept yet')
    return s
  }],
  ['what can be done with one', () => {
    const s = html(<CaptureActions d={dumps[0]} onCompare={noop} onEditing={noop} onEdit={noop} onRemove={noop} />)
    has(s, 'Compare with…', 'Open in Kubernetes States', '/api/k8sdumps/1/download', 'Name, case and note', 'Do not keep for good', 'Delete…')
    not(html(<CaptureActions d={dumps[2]} onCompare={noop} onEditing={noop} onEdit={noop} onRemove={noop} />), 'Download', 'Compare')
    has(html(<EditCapture d={dumps[0]} onSave={noop} onClose={noop} />), 'value="Before the failover"', 'value="CS0012345"', 'The customer restarted a node.</textarea>')
    has(html(<Said said={{ text: 'x is in the trash for a day.', undo: dumps[0] }} onUndo={noop} />), 'Undo', 'role="status"')
    has(html(<TrashList start trash={[{ ...dumps[1], trashedAt: '2026-12-23T00:00:00Z', trashedWhy: 'retention: captures older than 30 days go' }]} />), 'In the trash: 1', 'Bring back', 'Delete for good', 'older than 30 days')
  }],
  ['an upload shows how far it is', () => {
    has(html(<DropZone max={8 * 1024 ** 3} onKept={noop} />), 'cluster-dump.tar.gz', 'up to 8.0 GB', 'Choose a file')
    const s = html(<DropZone start={{ name: 'a.tar.gz', size: 1048576, share: 0.427, left: 1 }} onKept={noop} />); has(s, 'Uploading a.tar.gz: 42 % of 1.0 MB, 1 more after it', 'aria-valuenow="42"', 'Cancel')
    const r = html(<DropZone start={{ name: 'a.tar.gz', size: 1, share: 1, reading: true, left: 0 }} onKept={noop} />); has(r, 'has arrived. Reading it…'); not(r, 'aria-valuenow', 'Cancel')
    if (typeof uploadDump !== 'function') throw new Error('no upload')
  }],
  ['how long they stay, and what a new setting would remove', () => {
    has(html(<Retention setting={{ mode: 'days', days: 30 }} bytes={3 * 1024 ** 3} free={9 * 1024 ** 3} n={4} />), 'Captures older than 30 days are removed.', '4 captures, 3.0 GB; 9.0 GB free')
    has(html(<Retention setting={{ mode: 'all' }} start={{ open: true, would: [{ id: 1, label: 'Before', bytes: 1048576 }], last: { at: '2026-12-23T00:00:00Z', text: '1 capture was moved', removed: [{ id: 1 }] } }} />), 'This removes 1 capture now, 1.0 MB:', 'Remove them and keep the setting', '1 capture was moved')
  }],
  ['conditions and series', () => {
    const w = { id: 3, text: 'A database cluster leaves ready', cluster: 'lab · one', cool: 30, waiting: true, lastAt: '2026-12-22T10:00:00Z', lastText: 'mongo left ready: it says error.', taken: 1, dump: 2 }
    const s = html(<WhenBody clusters={clusters} when={[w, { ...w, id: 4, lastAt: '', taken: 0, dump: 0 }]} runs={[run]} onOpen={noop} />)
    has(s, 'A database cluster leaves ready', 'at most one capture in 30 minutes', '1 capture kept', 'It has not happened yet', 'Open the last one', '3 of 13 taken', 'aria-valuenow="3"', 'The next is due', 'When something happens…', 'Every few minutes…')
    has(html(<WhenBody clusters={[]} when={[]} runs={[]} />), 'No cluster that DBCanvas runs is up now')
    has(html(<WhenForm clusters={clusters} start={{ kind: 'restarts' }} />), 'More than so many times', 'lab · k3d-one (pxc)', 'Wait for it'); not(html(<WhenForm clusters={clusters} />), 'More than so many times')
    has(html(<RunForm clusters={clusters} />), 'That is 13 captures, the first at once', 'Start the series'); has(html(<RunForm clusters={clusters} runs={[run]} />), 'A series runs on this cluster already'); has(html(<RunForm clusters={clusters} start={{ every: 2, hours: 168 }} />), 'holds up to 300')
    return s
  }],
  ['both before the first answer', () => { has(html(<CaptureList />), 'Loading the captures…', 'Choose a file'); has(html(<CaptureWhen />), 'Capture by itself', 'Loading…') }],
]

export default function run_(check) { for (const [name, fn] of checks) check(`operator summary, captures: ${name}`, () => fn() || 'ok') }
