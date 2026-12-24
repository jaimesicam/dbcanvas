// Operator Summary: Compare and the strip of a cluster's captures. ops-compare.json is the server's own answer
// for two real captures of one PXC cluster, before and after its buffer pool was raised above its memory limit
// (app/opscompare_test.go writes it with OPS_COMPARE_JSON); its problems are put in here.
import { renderToString } from 'react-dom/server'
import real from './ops-compare.json'
import { ctxOf } from './ops-shell.jsx'
import { decodeLink } from '../src/lib/k8sBoard.js'
import { statesCompare } from '../src/lib/k8sHandoff.js'
import { compareChips, compareText, shownRows, sidesOf, valueText } from '../src/lib/opsCompare.js'
import { setTimeZoneMode } from '../src/lib/time.js'
import CompareView, { AskWhich, CompareBody, Differences, Messages, ctxOn } from '../src/pages/opsum/CompareView.jsx'
import SeriesStrip, { SeriesView } from '../src/pages/opsum/SeriesStrip.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be there`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }

const prob = (id, src, title, severity, detail) => ({ id, src, sig: id, title, severity, detail, now: true })
const r = {
  ...real, a: { ...real.a, src: 'dump:11' }, b: { ...real.b, src: 'dump:12' },
  new: [prob('oom', 'dump:12', 'ospxc-pxc-2 is killed for memory', 'critical', 'Started 14:41 UTC, 1 minute after the first change.')],
  still: [], gone: [prob('old', 'dump:11', 'It was slow', 'warning', 'Not in the later capture.')],
  messages: [{ state: 'new', level: 'ERROR', message: 'secret "ospxc-backup-s3" not found', a: 0, b: 212, rateB: 318, src: 'dump:12', cite: { file: 'default/op.log', line: 9 } }], messagesSay: '1 new message.',
}
const cap = (id, at, problems, more) => ({ dump: id, src: `dump:${id}`, name: `ospxc ${id}`, at: Date.parse(at), cluster: 'x', problems, healthy: !problems.length, say: problems.length ? `${problems.length} problems` : 'healthy', ...more })
const two = [{ id: 'oom', title: 'Killed', severity: 'critical', now: true }, { id: 'tls', title: 'TLS', severity: 'warning', now: true }]
const series = { cluster: 'x', label: 'default/ospxc', healthy: 'Last healthy at 22 Dec 10:02 UTC.', captures: [cap(12, '2026-12-22T14:06:00Z', two, { here: true }), cap(11, '2026-12-22T10:02:00Z', [])] }

export default async function checks(check) {
  const all = [
    ['the account, the three columns and the table', () => {
      const h = html(<CompareBody ctx={ctxOf()} r={r} />)
      has(h, r.line, 'New', 'Still there', 'Gone', 'ospxc-pxc-2 is killed for memory', 'No problem is in both.', 'Every difference that matters', 'First change', 'OOMKilled', 'innodb_buffer_pool_size', 'Every object, in States', 'Configuration, line by line', 'dbcanvas opsummary compare')
      not(h, 'undefined', 'NaN', '[object')
      return h
    }],
    ['the chips count, the word finds, and what is not there says none', () => {
      const chips = compareChips(r.rows); same(chips[0], ['', 'All', r.rows.length]); same(chips.slice(1).reduce((n, c) => n + c[2], 0), r.rows.length, 'every row under one chip')
      same(shownRows(r.rows, { cat: 'Pod' }).every((x) => x.cat === 'Pod'), true); same(shownRows(r.rows, { find: 'oomkilled' }).length > 0, true); same(shownRows(r.rows, { find: 'nothing like it' }), [])
      same([valueText(''), valueText('0'), valueText(undefined)], ['none', '0', 'none'])
    }],
    ['nothing differs, and more rows than are drawn', () => {
      const none = { ...r, rows: [], config: [], images: [], messages: [], new: [], gone: [], firstSay: '', firstAt: 0, notes: ['The later capture has no list of Node.'] }
      has(html(<CompareBody ctx={ctxOf()} r={none} />), 'Nothing that matters is different.', 'No new problem.', 'has no list of Node')
      const many = { ...r, left: 7, rows: Array.from({ length: 150 }, (_, i) => ({ ...r.rows[0], id: `r${i}` })) }
      has(html(<Differences ctx={ctxOf()} r={many} />), 'Show all 150', '7 more differences')
      has(html(<Messages ctx={ctxOf()} r={r} />), 'error · 0 → 212 (318 an hour)', 'Open the line')
    }],
    ['the earlier capture is before, until it is swapped', () => {
      const a = { src: 'dump:2', at: 20 }, b = { src: 'dump:1', at: 10 }
      same(sidesOf(a, b).map((x) => x.src), ['dump:1', 'dump:2']); same(sidesOf(b, a).map((x) => x.src), ['dump:1', 'dump:2']); same(sidesOf(a, b, true).map((x) => x.src), ['dump:2', 'dump:1'])
    }],
    ['what is of the other capture opens that one', () => {
      const went = []
      const ctx = { ...ctxOf(), openCapture: (...x) => went.push(x), openProblem: (id) => went.push(id) }
      ctxOn(ctx, 'dump:12').openProblem('p'); ctxOn(ctx, 'dump:11').openProblem('q'); ctxOn(ctx, 'dump:11').openFile('a', 3)
      same(went, ['p', ['dump:11', { problem: 'q', step: 0 }], ['dump:11', { file: 'a', line: 3 }]])
    }],
    ['the link to States carries both captures', () => {
      const l = decodeLink(statesCompare('dump:11', 'dump:12')); same([l.src, l.cmp], ['dump:12', 'dump:11']); same(decodeLink('#diagnose/k8s?c=dump:1&cmp=junk').cmp, undefined)
    }],
    ['as Markdown', () => {
      const t = compareText(r); has(t, '## What changed between two captures', '**New**', '- ospxc-pxc-2 is killed for memory (critical)', '| Kind | Object | Field | Before | After |', '(first)', 'marked "first"'); not(t, 'highlighted', 'undefined')
    }],
    ['the strip and the list of captures', () => {
      setTimeZoneMode('utc')
      try {
        const strip = html(<SeriesView ctx={ctxOf()} series={series} onPick={() => {}} />); has(strip, '22 Dec 10:02', 'healthy', '2 problems', 'this one', 'compare', 'Last healthy at 22 Dec 10:02 UTC.')
        same(strip.indexOf('10:02 UTC</time>') < strip.indexOf('14:06 UTC</time>'), true, 'the oldest first')
        const list = html(<SeriesView ctx={ctxOf()} series={series} onPick={() => {}} roles={{ 'dump:11': 'Before', 'dump:12': 'After' }} list />); has(list, 'Before', 'After')
        same(html(<SeriesView ctx={ctxOf()} series={{ ...series, captures: series.captures.slice(0, 1) }} onPick={() => {}} />), '', 'alone')
        has(html(<SeriesView ctx={ctxOf()} series={{ ...series, captures: [] }} pending={3} onPick={() => {}} />), '3 older captures')
        return strip + list
      } finally { setTimeZoneMode('local') }
    }],
    ['before anything has come, and asked which', () => {
      html(<CompareView ctx={ctxOf()} a="dump:12" b="" onPick={() => {}} onClose={() => {}} />); has(html(<CompareView ctx={ctxOf()} a="dump:12" b="dump:11" onPick={() => {}} onClose={() => {}} />), 'Comparing the two captures', 'Swap'); html(<SeriesStrip ctx={ctxOf()} onPick={() => {}} />)
      const h = html(<AskWhich ctx={ctxOf()} dumps={[{ id: 11, capturedAt: '2026-12-22T10:02:00Z', cluster: 'ospxc' }, { id: 5, capturedAt: '2026-12-01T10:02:00Z', cluster: 'elsewhere', operator: 'pg' }]} series={[series]} onPick={() => {}} />); has(h, 'Captures of this cluster', 'Other captures', 'elsewhere')
      has(html(<AskWhich ctx={ctxOf()} dumps={[]} series={[]} onPick={() => {}} />), 'There is no other capture.')
      return h
    }],
  ]
  for (const [name, fn] of all) check(`ops compare: ${name}`, () => fn() || 'ok')
}
