// Operator Summary, the Backups tab, on what app/opsbackup*.go answers for four captures
// (ops-backup-data.json, written by opsbackup_test.go with OPS_BACKUP_JSON=<folder>): a PXC cluster with a daily
// schedule that failed, was missed and is too old to know; the PSMDB capture of testdata with restores and an
// open gap; a real PXC cluster whose schedule the operator never took up; a healthy PostgreSQL.
import { renderToString } from 'react-dom/server'
import data from './ops-backup-data.json'
import { ctxOf } from './ops-shell.jsx'
import { countText, dayLabel, lasted, lastWrong, months, pickRuns, runWord, sizeText } from '../src/lib/opsBackups.js'
import { setTimeZoneMode } from '../src/lib/time.js'
import BackupStrip, { StateMark, StripLegend } from '../src/pages/opsum/BackupStrip.jsx'
import BackupsTab, { BackupsView } from '../src/pages/opsum/BackupsTab.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 2500)}`); return s }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be there`); return s }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const utc = (fn) => () => { setTimeZoneMode('utc'); try { return fn() } finally { setTimeZoneMode('local') } }
const ctx = (more) => ctxOf(undefined, more)
const { pxc, psmdb, held, pg } = data

const checks = [
  ['words', () => {
    same(countText({ ok: 3, failed: 1, missed: 2, running: 0, unknown: 1 }), '3 succeeded, 1 failed, 2 did not run, 1 not known')
    same([lasted({ start: 1000, end: 126000 }), lasted({ start: 1000 }), lasted({ start: 1000, end: 3 * 3600000 + 1000 }), lasted({ start: 1000, end: 5000 })], ['2 min 5 s', '', '3 h', '4 s'])
    same([runWord({ state: 'running', said: 'Suspended' }), runWord({ state: 'running', said: 'Running' }), runWord({ state: 'running' }), runWord({ state: 'missed' })], ['Suspended', 'Running', 'Not started', 'Did not run'])
    same([sizeText('31956818'), sizeText('82.75KB'), sizeText('')], ['32.0 MB', '82.75KB', ''])
    same(months([{ day: '2026-12-30' }, { day: '2026-12-31' }, { day: '2027-01-01' }]).map((m) => [m.label, m.n]), [['Dec 2026', 2], ['Jan 2027', 1]])
  }],
  ['a schedule as a calendar: every day has words, a shape and its runs', utc(() => {
    const s = pxc.schedules.find((x) => x.name === 'daily')
    same(s.days.map((d) => d.state), ['none', 'unknown', 'failed', 'unknown', 'unknown', 'succeeded', 'missed', 'succeeded', 'succeeded', 'missed', 'failed', 'missed'])
    same([lastWrong(s.days), dayLabel(s.days[2]), dayLabel(s.days[0])], ['2026-12-21', '12 Dec 2026: 1 failed', '10 Dec 2026: nothing was due'])
    const h = html(<BackupStrip ctx={ctx()} s={s} onRun={() => {}} />)
    has(h, 'every day at 00:00 UTC', '0 0 * * *', 'the last 3 are kept', 'aria-label="16 Dec 2026: 1 did not run"', 'aria-pressed="true"', 'data-state="missed"', 'No backup was made at this time.', 'next 2026-12-22 00:00')
    has(html(<BackupStrip ctx={ctx()} s={s} onRun={() => {}} start="2026-12-13" />), 'Too old to know: only the last 3 successful backups are kept.')
    has(html(<BackupStrip ctx={ctx()} s={s} onRun={() => {}} start="2026-12-20" />), 'Show this run')
    if ((h.match(/aria-label="\d+ Dec 2026/g) || []).length !== 12) throw new Error('a day is missing')
    const shapes = ['succeeded', 'failed', 'missed', 'running', 'unknown', 'none'].map((x) => html(<StateMark state={x} />).replace(/class="[^"]*"|data-state="\w+"/g, ''))
    same(new Set(shapes).size, 6, 'shapes without their colours')
    has(html(<StripLegend />), 'Succeeded', 'Failed', 'Did not run', 'Not over yet', 'Not known', 'Nothing was due')
    return h
  })],
  ['a long calendar opens on its last days', () => {
    const days = Array.from({ length: 92 }, (_, i) => ({ day: new Date(Date.UTC(2026, 8, 1 + i)).toISOString().slice(0, 10), state: 'succeeded', slots: [], n: { ok: 1 } }))
    const h = html(<BackupStrip ctx={ctx()} s={{ name: 'x', tone: 'good', lead: 'y', days, zone: 'UTC' }} onRun={() => {}} />)
    has(h, 'Show all 92 days'); same((h.match(/data-state=/g) || []).length, 35)
  }],
  ['the tab: the newest point first, why it is not good, a run with its reason', utc(() => {
    const h = html(<BackupsView ctx={ctx()} v={pxc} />)
    const order = ['The newest moment that can be restored', 'Point-in-time recovery', '>Schedules<', '>Backups<', '>Storages<'].map((x) => h.indexOf(x))
    if (order.some((x, i) => x < 0 || (i && x < order[i - 1]))) throw new Error(`order: ${order}`)
    has(h, '2026-12-18 09:00:00 UTC', 'The newest scheduled backup did not run.', 'The storage refused access: ', 'Sunday is 0', 'named, and defined nowhere', 'none was made', 'Failed or did not run')
    const r = pxc.runs.find((x) => x.reason?.startsWith('The storage refused'))
    has(html(<BackupsView ctx={ctx()} v={pxc} start={r.id} />), 'The log of the backup', 'Expected', 'Its Secret', 's3-keys', 'Show on the timeline')
    not(h, 'hunter2', 'undefined', 'NaN', '—')
    same(pickRuns(pxc.runs, { state: 'wrong' }).length, 5); same(pickRuns(pxc.runs, { schedule: '-' }).length, 0)
    return h
  })],
  ['restores, and a gap that is still open', utc(() => {
    const h = html(<BackupsView ctx={ctx()} v={psmdb} />)
    has(h, '2026-09-21 23:00:22 UTC', '>Restores<', 'restore2', 'to 2026-09-21 22:56:50 UTC', 'and still open', 'asks for a new backup', 'No schedule takes backups of this cluster.', 'Not scheduled')
    not(h, 'undefined', 'NaN')
    return h
  })],
  ['a schedule the operator never took up, and a backup it holds back', utc(() => {
    const h = html(<BackupsView ctx={ctx()} v={held} />)
    has(h, 'Nothing to restore from', 'has not taken this schedule up', 'Suspended', 'its Secret does not exist', 'does not exist: ospxc-backup-s3')
    return h
  })],
  ['a healthy cluster is short, and chips do not empty the tab', utc(() => {
    const h = html(<BackupsView ctx={ctx()} v={pg} />)
    has(h, 'It has not been due yet', 'every Saturday at 00:00', 'Inferred'); not(h, '>Restores<', 'Failing', 'that were due')
    has(html(<BackupsView ctx={ctx({ filters: { pod: 'x' } })} v={pg} />), 'chips change nothing here', 'It has not been due yet')
    has(html(<BackupsView ctx={ctx({ filters: { ns: 'elsewhere' } })} v={pg} />), 'No schedule is set')
    has(html(<BackupsTab ctx={ctx()} />), 'Reading the backups')
    return h
  })],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, backups: ${name}`, () => fn() || 'ok') }
