// k8s-time.jsx: the checks of time on the Kubernetes States page: the journal, the recorder, the
// replay, the changes, history, comparing and recordings. Run from render.jsx.
import { renderToString } from 'react-dom/server'
import * as T from '../src/lib/k8sTime.js'
import { mergeBoard, mergeDelta } from '../src/lib/k8sBoard.js'
import { isHighlighted, changeNote, isFresh } from '../src/lib/k8sStates.js'
import Strip, { Track, Preview, Chips, RecordingFacts, KeepThis } from '../src/pages/k8s/Strip.jsx'
import ReplayBanner from '../src/pages/k8s/ReplayBanner.jsx'
import JournalView, { JournalTable } from '../src/pages/k8s/JournalView.jsx'
import EntryDetail, { EntryView, Diff } from '../src/pages/k8s/EntryDetail.jsx'
import HistoryTab, { HistoryBody, Generation } from '../src/pages/k8s/HistoryTab.jsx'
import Compare, { CompareResult, sourceOptions } from '../src/pages/k8s/Compare.jsx'
import Recordings, { RecordingsList } from '../src/pages/k8s/Recordings.jsx'
import WhileAway, { AwayLine } from '../src/pages/k8s/WhileAway.jsx'
import NoteEditor from '../src/pages/k8s/NoteEditor.jsx'
import NotesOf from '../src/pages/k8s/NotesOf.jsx'
import useBoard from '../src/pages/k8s/useBoard.js'
import { setTimeZoneMode, timeZoneMode } from '../src/lib/time.js'
import { T0, boardAt, comparison, entryAnswer, history, journal, many, recordings, summary } from './k8s-time-data.js'

const must = (ok, what) => { if (!ok) throw new Error(what) }
const eq = (got, want, what) => must(JSON.stringify(got) === JSON.stringify(want), `${what}: ${JSON.stringify(got)}, not ${JSON.stringify(want)}`)
const has = (html, ...texts) => { for (const t of texts) must(html.includes(t), `"${t}" is not on the page`); return html }
const text = (el) => renderToString(el).replaceAll('<!-- -->', '')
const none = () => {}
const at = (m, s = 0, ms = 0) => T0 + m * 60e3 + s * 1000 + ms

export const timeCtx = (extra = {}) => ({
  src: 'live:8/f1', source: { kind: 'live' }, live: true, at: null, entries: journal(), board: boardAt(at(20)), goTo: none, goLive: none, open: none, send: () => true, wallNow: at(20),
  recording: { from: at(0), to: at(17), entries: 50, bytes: 1.2e6, limitBytes: 50 << 20, limitMs: 7200e3 }, status: { state: 'watching' }, feed: { label: 'lab-k3d · cluster-01' },
  replay: { can: true, speed: 8, hasPrev: true, hasNext: false, prev: none, next: none, toggle: none, setSpeed: none }, annotations: new Map(), ...extra,
})

export function k8sTimeChecks(check) {
  const zone = timeZoneMode()
  setTimeZoneMode('utc')

  check('k8s time: entries are kept once, in order, and what was there already is no change', () => {
    const j = journal()
    let l = T.mergeEntries([], [{ seq: 0, t: 1, op: 'base' }, ...j.slice(5)])
    l = T.mergeEntries(l, j.slice(0, 8))
    eq(l.map((e) => e.seq), j.map((e) => e.seq), 'order')
    must(T.mergeEntries(l, []) === l, 'nothing new must not make a new list')
    eq(T.mergeEntries(l, [], { from: at(16) }).length, 2, 'older than the recording')
    eq(T.mergeEntries(l, [], { max: 3 }).map((e) => e.seq), j.slice(-3).map((e) => e.seq), 'the newest are kept')
    eq(T.dropEntries(l, [1]).length, j.length - 1, 'dropped')
    return 'ok'
  })

  check('k8s time: a replay stops at each update, not at each entry nor at a quiet one', () => {
    const steps = T.stepsOf(journal())
    eq(steps.map((t) => (t - T0) / 1000), [2, 131, 132.09, 133.02, 134, 140, 840, 1019, 1020], 'steps')
    eq(T.stepFrom(steps, null, -1), at(17), 'back from now')
    eq(T.stepFrom(steps, at(2, 11), -1), at(0, 2), 'back')
    eq(T.stepFrom(steps, at(2, 11), 1), at(2, 12, 90), 'on')
    eq(T.stepFrom(steps, at(17), 1), null, 'past the last')
    eq(T.stepFrom([], null, -1), null, 'nothing recorded')
    return 'ok'
  })

  check('k8s time: the clock runs at its speed, skips what is quiet and ends at the end', () => {
    const steps = T.stepsOf(journal())
    const end = at(20)
    let r = T.advance(at(2, 11), 100, 1, steps, end)
    eq([r.clock - at(2, 11), r.at, r.done], [100, null, false], 'a tenth of a second at x1')
    r = T.advance(at(2, 11), 1000, 1, steps, end)
    eq(r.at, null, 'the change at .09 is not reached yet')
    r = T.advance(at(2, 11), 1000, 8, steps, end)
    eq(r.at, at(2, 14), 'several changes in one tick: the last')
    r = T.advance(at(2, 20), 100, 1, steps, end)
    eq(at(14) - r.clock, 2000, 'eleven quiet minutes are not waited out')
    let clock = at(0)
    let n = 0
    for (; n < 100000; n++) { r = T.advance(clock, 100, 8, steps, end); clock = r.clock; if (r.done) break }
    must(r.done && n < 400, `it took ${n} ticks`)
    return 'ok'
  })

  check('k8s time: a moment lights what had just changed and keeps what had just gone', () => {
    const now = at(2, 14)
    const before = boardAt(at(2))
    const s = T.momentState(boardAt(now), journal(), now, { card: (uid) => { const obj = before.objects.find((o) => o.uid === uid); return obj ? { obj, edges: before.edges.filter((e) => e.to === uid) } : null } })
    const sts = s.byKey.get('u-sts')
    must(isHighlighted(sts, 'Ready', now) && changeNote(sts, 'Ready', now) === 'was 3/3', 'the StatefulSet is not lit')
    must(isFresh(s.byKey.get('u-pxc-2b'), now), 'the new pod is not marked new')
    must(!isFresh(s.byKey.get('u-pxc-0'), now), 'an old pod is marked new')
    const dead = s.byKey.get('u-pxc-2')
    must(dead?.gone === at(2, 12) && dead.tone === 'gone' && dead.summary === 'Running 3/3', 'the deleted pod is not kept as it was')
    must(s.graph.out.get('u-sts').some((e) => e.uid === 'u-pxc-2'), 'the deleted pod left its workload')
    must(s.byKey.get('u-ha-2')?.gone, 'one never seen is still shown by its name')
    must(s.board.objects === s.objects, 'the board and the state differ')
    const put = T.momentState(boardAt(now), journal(), now, { dismissed: new Set(['u-pxc-2', 'u-ha-2']) })
    must(!put.byKey.has('u-pxc-2'), 'a dismissed one came back')
    must(!T.momentState(boardAt(at(10)), journal(), at(10)).objects.some((o) => o.gone), 'a deletion of minutes ago stays for ever')
    must(T.momentState(null, [], 5).objects.length === 0, 'nothing known')
    return 'ok'
  })

  check('k8s time: a tab that was away shows what it missed, and a deletion has its own time', () => {
    let s = mergeBoard(null, boardAt(at(1)), 1000)
    s = mergeDelta(s, { objects: [{ ...boardAt(at(3)).objects[1] }], gone: ['u-pxc-2'] }, 5000)
    s = T.stampGone(s, journal())
    eq(s.byKey.get('u-pxc-2').gone, at(2, 12), 'when it went')
    must(!isHighlighted(s.byKey.get('u-sts'), 'Ready', 900000), 'still lit after a quarter of an hour')
    must(isHighlighted(T.relight(s, 2000, 900000).byKey.get('u-sts'), 'Ready', 900000), 'not lit on coming back')
    must(T.relight(s, 6000, 900000) === s, 'nothing missed is nothing new')
    return 'ok'
  })

  check('k8s time: marks are tall for what came or went, and take the worst colour of their column', () => {
    const cols = T.columnsOf(journal(), at(0), at(20), 200)
    const drain = cols.find((c) => c.i === Math.floor((133 / 1200) * 200))
    eq([drain.tall, drain.low], ['warn', 'bad'], 'the drain')
    must(cols.some((c) => c.n === 0 && c.quiet > 0), 'quiet ones leave a trace')
    eq(T.columnsOf(journal(), at(5), at(5), 100), [], 'no window')
    eq(T.gapsOf(journal(), { more: [{ from: at(13, 30), to: at(15) }] }).map((g) => [g.from, g.to]), [[at(13), at(15)]], 'gaps join')
    eq(T.gapsOf(journal(), { lost: at(18), now: at(19) }).length, 2, 'not watched now')
    eq(T.ticksOf(at(0), at(20), 5).map((t) => T.clock(t, false)), ['13:00', '13:05', '13:10', '13:15', '13:20'], 'ticks')
    const sum = T.summaryColumns({ bucketMs: 60e3, buckets: [{ t: at(1), add: 1, mod: 0, del: 0, events: 0, worst: '' }, { t: at(8), mod: 3, worst: 'bad' }] }, at(0), at(10), 10, at(5))
    eq(sum.map((c) => [c.i, c.tall, c.low]), [[1, 'new', null]], 'the server counts what the list does not reach')
    return 'ok'
  })

  check('k8s time: twenty thousand changes are quick to draw and to filter', () => {
    const l = many(20000)
    const t = performance.now()
    const cols = T.columnsOf(l, T0 - 7200e3, T0, 300)
    T.stepsOf(l); T.filterEntries(l); T.gapsOf(l)
    const took = performance.now() - t
    must(cols.length <= 300, 'more columns than there is room for')
    must(took < 400, `it took ${Math.round(took)} ms`)
    const html = text(<JournalTable rows={T.filterEntries(l).rows} onPick={none} />)
    must((html.match(/data-seq/g) || []).length < 60, 'every row is drawn')
    return html
  })

  check('k8s time: changes in words', () => {
    const j = journal()
    eq(T.entryText(j[1]), 'Schedulable true → false; spec.unschedulable: true', 'values')
    eq(T.entryText(j[2]), 'deleted, was healthy', 'deleted')
    eq(T.entryText({ op: 'gap', t: 0, until: 60e3 }), 'not watched for 1 min', 'gap')
    eq(T.entryText({ op: 'mod' }), 'changed', 'no values')
    eq(T.entryText({ op: 'mod', changes: [1, 2, 3, 4, 5].map((k) => ({ key: `k${k}`, to: 'x' })) }), 'k1: x; k2: x; k3: x; and 2 more', 'many')
    eq(T.mergeEntries([], [{ seq: 1, t: 5, op: 'event', quiet: true }, { seq: 2, t: 6, op: 'event', quiet: true }], { from: 5 }).length, 1, 'events from before the recording')
    eq(T.whoText(j[1]), 'kubectl drain', 'kubectl')
    eq(T.whoText(j[7]), 'scheduler', 'an event')
    eq(T.whoText({ op: 'mod', by: 'manager', byText: 'the PXC operator' }), 'the PXC operator', 'the server knows the writer')
    eq(T.foldText(j).text, '34 scheduling retries', 'folded')
    eq(T.foldText([{ quiet: true, op: 'mod' }, { quiet: true, op: 'event' }]).text, '1 repeated event and 1 status update', 'one of each')
    eq([0, 9e3, 60e3, 1085e3, 4320e3, 2 * 86400e3 + 3 * 3600e3].map(T.lasting), ['0 s', '9 s', '1 min', '18 min 5 s', '1 h 12 min', '2 d 3 h'], 'lengths')
    eq(T.watchText({ status: { state: 'watching' }, updatedAt: 1000, recording: { limitMs: 7200e3 } }, 2500), 'watching · updated 1 s ago · recording 2 h', 'watching')
    eq(T.watchText({ status: { state: 'reconnecting', retryAt: 5000 } }, 1000), 'reconnecting in 4 s', 'reconnecting')
    eq(T.watchText(undefined), '', 'nothing')
    return 'ok'
  })

  check('k8s time: the filters of the changes, and what they fold', () => {
    const j = journal()
    const f = (p) => T.filterEntries(j, { ...T.NO_FILTER, ...p })
    eq([f({}).folded.length, f({}).total], [34, j.length - 1], 'all')
    eq(f({ quiet: true }).folded.length, 0, 'show all')
    const kinds = (r) => r.rows.filter((e) => e.op !== 'gap')
    must(kinds(f({ preset: 'deleted' })).length === 2 && kinds(f({ tone: 'gone' })).length === 2, 'deleted')
    must(kinds(f({ preset: 'asked' })).every((e) => e.kind === 'Node'), 'settings')
    eq(kinds(f({ text: 'DRAIN node-c' })).length, 1, 'words, any order')
    eq(kinds(f({ uid: 'u-sts' })).length, 1, 'one object')
    eq(kinds(f({ tone: 'bad' })).length, 1, 'broken')
    must(f({ preset: 'deleted' }).rows.some((e) => e.op === 'gap'), 'a gap is never filtered away')
    const csv = T.entriesCSV([{ op: 'mod', t: T0, kind: 'Pod', name: '=1+1', changes: [{ key: 'a', from: 'x,"y"', to: 'z' }] }])
    has(csv, "'=1+1", '"a x,""y"" → z"', '2026-12-22T13:00:00.000Z')
    return 'ok'
  })

  check('k8s time: two moments become one board', () => {
    const s = T.compareState(comparison(), boardAt(at(1)), boardAt(at(5)))
    must(isHighlighted(s.byKey.get('u-sts'), 'Ready', at(500)), 'what is different fades')
    must(s.byKey.get('u-pxc-2').gone === at(2, 12) && s.byKey.get('u-pxc-2').tone === 'gone', 'what only the first had is not kept')
    must(isFresh(s.byKey.get('u-pxc-2b'), at(500)), 'what is new is not lit')
    must(s.graph.out.get('u-sts').some((e) => e.uid === 'u-pxc-2'), 'the gone pod left its workload')
    eq(T.compareState(null, null, null).objects, [], 'nothing')
    return 'ok'
  })

  check('k8s time: when a cluster was last looked at, with storage and without', () => {
    const was = globalThis.localStorage
    try {
      const kept = {}
      Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: { getItem: (k) => kept[k] ?? null, setItem: (k, v) => { kept[k] = v } } })
      T.lookedNow('live:1/a', 5000)
      eq(T.lookedAt('live:1/a'), 5000, 'kept')
      kept['dbcanvas.k8s.looked'] = '[broken'
      eq(T.lookedAt('live:2/b'), 0, 'damaged storage')
      Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw new Error('denied') } })
      T.lookedNow('live:3/c', 7000)
      eq(T.lookedAt('live:3/c'), 7000, 'no storage')
    } finally { Object.defineProperty(globalThis, 'localStorage', { configurable: true, writable: true, value: was }) }
    return 'ok'
  })

  check('k8s time: the recorder, live and replaying', () => {
    const live = text(<Strip ctx={timeCtx()} />)
    has(live, 'Live', 'Keep recording', 'Keep this recording', '1.1 MB of 50 MB', 'the last 2 h kept', 'drain started', 'not watched 13:13 to 13:14', 'bookmark', 'role="slider"')
    const past = text(<Strip ctx={timeCtx({ at: at(2, 14) })} />)
    has(past, 'Replaying', 'aria-valuetext="13:02:14 UTC"')
    const rec = text(<Strip ctx={timeCtx({ src: 'rec:5' })} />)
    has(rec, 'A kept recording of', 'At the end')
    must(!rec.includes('Keep this recording'), 'a kept recording is kept again')
    must(text(<div><Strip ctx={timeCtx({ src: 'dump:3' })} /></div>) === '<div></div>', 'a capture has no recorder')
    return live
  })

  check('k8s time: the recorder with nothing in it', () => {
    text(<div><Strip /></div>)
    has(text(<Strip ctx={{ src: 'live:1/a' }} />), 'Recording starts with')
    text(<Strip ctx={timeCtx({ entries: null, recording: null, replay: undefined, status: undefined, board: null })} />)
    has(text(<RecordingFacts rec={{ failed: 'The recording cannot be written: disk full' }} />), 'disk full')
    text(<KeepThis ctx={timeCtx()} w={{ from: at(0), to: at(5) }} onClose={none} />)
    text(<Chips ctx={timeCtx()} w={{ from: at(0), to: at(20) }} bookmarks={[]} bursts={summary(at(0), at(20)).bursts} entries={[]} gaps={[]} />)
    return text(<Track ctx={timeCtx()} box={{ current: null }} width={800} w={{ from: at(0), to: at(20) }} cols={[]} gaps={[]} entries={[]} stop={at(20)} />)
  })

  check('k8s time: what is under the pointer', () => {
    const html = text(<Preview px={100} width={900} t={at(2, 13)} near={3000} entries={journal()} stop={at(20)} />)
    has(html, 'changes', 'cluster1-pxc-2', 'and ')
    has(text(<Preview px={100} width={900} t={at(8)} near={3000} entries={journal()} stop={at(20)} />), '1 scheduling retry')
    has(text(<Preview px={100} width={900} t={at(1)} near={3000} entries={journal()} stop={at(20)} />), 'No change')
    has(text(<Preview px={1} width={900} t={at(13, 30)} near={3000} entries={journal()} gaps={T.gapsOf(journal())} stop={at(20)} />), 'Not watched 13:13:00 to 13:14:00')
    return html
  })

  check('k8s time: the banner of a replayed board', () => {
    has(text(<ReplayBanner ctx={timeCtx({ at: at(2, 5) })} />), 'The board at 13:02:05 UTC', '17 min 55 s', 'Back to live')
    has(text(<ReplayBanner ctx={timeCtx({ at: at(13, 30) })} />), 'Not watched from')
    must(text(<div><ReplayBanner ctx={timeCtx()} /><ReplayBanner /></div>) === '<div></div>', 'a banner on a live board')
    return 'ok'
  })

  check('k8s time: the changes', () => {
    const html = text(<JournalView ctx={timeCtx()} />)
    has(html, 'cluster1-pxc', 'Ready 3/3 → 2/3', 'kubectl drain', '34 scheduling retries are folded', 'Show all', 'Download as CSV', 'Send this window to an investigation', 'The cluster was not watched.')
    has(text(<JournalView ctx={timeCtx({ at: at(2, 11) })} />), 'aria-current="true"', 'Node node-c')
    has(text(<JournalView ctx={timeCtx({ entries: [] })} />), 'Nothing has changed since')
    has(text(<JournalView ctx={timeCtx({ src: 'dump:1' })} />), 'A capture is one moment')
    has(text(<JournalView ctx={timeCtx({ src: 'dump:1', comparing: true, board: { compare: { entries: journal().slice(1, 3), title: 'A compared with B' } } })} />), 'What is different', 'A compared with B')
    text(<JournalView ctx={{ src: 'live:1/a' }} />)
    text(<div><JournalView /></div>)
    return html
  })

  check('k8s time: one change in full', () => {
    const j = journal()
    const html = text(<EntryView ctx={timeCtx()} entry={j[1]} data={entryAnswer(j[1])} />)
    has(html, 'unschedulable: true', '212 lines the same', 'Changed by kubectl drain.', 'It wrote spec.unschedulable, spec.taints.', 'Nothing else changed in the 2 minutes before.', 'What followed from it', '+1 s')
    has(text(<EntryView ctx={timeCtx()} entry={j[2]} data={{}} />), 'does not say who deleted', 'Nothing related changed.')
    has(text(<EntryView ctx={timeCtx()} entry={j.find((e) => e.op === 'gap')} />), 'was not watched')
    has(text(<EntryView ctx={timeCtx()} entry={j[7]} err="gone from the recording" />), 'volume node affinity conflict', 'gone from the recording')
    text(<EntryDetail ctx={timeCtx()} entry={null} />)
    text(<Diff lines={null} cut />)
    return html
  })

  check('k8s time: the history of one object', () => {
    const html = text(<HistoryBody ctx={timeCtx()} h={history()} />)
    has(html, 'Pending → Running', 'Generation 7, observed 6', 'has not acted on the last change yet', '3 restarts', 'Others that had this name', 'deleted')
    has(text(<HistoryBody ctx={timeCtx()} h={{ uid: 'x', entries: [] }} />), 'Nothing about it changed')
    must(!text(<div><Generation gen={{ generation: 3, observed: 0 }} /></div>).includes(', observed'), 'a kind that does not say')
    has(text(<HistoryTab ctx={timeCtx()} obj={{ key: 'u-sts' }} />), 'Reading its history')
    has(text(<HistoryTab ctx={timeCtx({ src: 'dump:1', board: null })} obj={{ key: 'u-sts', createdAt: '2026-12-22T12:00:00Z' }} />), 'A capture is one moment')
    text(<div><HistoryTab ctx={timeCtx()} /></div>)
    return html
  })

  check('k8s time: comparing', () => {
    const html = text(<CompareResult r={comparison()} />)
    has(html, '2 changed, 1 new, 1 gone, 2 the same', 'Ready 3/3 → 2/3', 'changes in between')
    has(text(<CompareResult r={{}} />), 'Nothing is different.')
    has(text(<Compare ctx={timeCtx()} sources={{ targets: [{ stackId: 8, frameId: 'f1', stackName: 'lab', label: 'k3d' }], dumps: [{ id: 2, cluster: 'c', capturedAt: '2026-12-22T12:00:00Z' }], uploads: [] }} onClose={none} />), 'lab · k3d', 'Captures')
    text(<Compare onClose={none} />)
    eq(sourceOptions(null, null), [], 'no source')
    return html
  })

  check('k8s time: the kept recordings', () => {
    const html = text(<RecordingsList list={recordings()} open="rec:4" onOpen={none} onRename={none} onRemove={none} />)
    has(html, 'node-c drained', '1 bookmark', '20 min', 'kept by jaime', 'recordings/5/export', '1 change')
    has(text(<RecordingsList list={[]} />), 'No recording is kept yet')
    has(text(<Recordings ctx={null} />), 'Reading the list', 'Import a recording')
    return html
  })

  check('k8s time: while away, and notes', () => {
    const j = journal()
    has(text(<AwayLine ctx={timeCtx()} since={at(-20)} data={{ n: 9, text: '1 node drained, 4 pods deleted', first: j[1] }} />), 'While you were away.', '12:40 UTC', '1 node drained', 'Go to the first change')
    must(text(<div><AwayLine since={5} data={{ n: 0, text: '' }} /><AwayLine /><WhileAway /><WhileAway ctx={timeCtx()} /></div>) === '<div></div>', 'a line about nothing')
    has(text(<NoteEditor ctx={timeCtx({ at: at(3) })} uid="u" onClose={none} />), 'Save the note', '13:03:00 UTC')
    const note = j.find((e) => e.op === 'note')
    has(text(<NotesOf ctx={timeCtx({ annotations: new Map([['u-pxc-2b', [note]]]) })} uid="u-pxc-2b" />), 'it waits for that node', 'jaime')
    must(text(<div><NotesOf /><NotesOf ctx={timeCtx()} uid="x" /></div>) === '<div></div>', 'notes of nothing')
    return 'ok'
  })

  check('k8s time: the board before anything is read', () => {
    const Probe = ({ src, live }) => { const b = useBoard(src, { live }); return <p>{`${b.state.objects.length} ${b.loading} ${b.replay.can}`}</p> }
    has(text(<Probe src="live:1/a" live />), '0 true false')
    return text(<Probe src="" />)
  })

  setTimeZoneMode(zone)
}
