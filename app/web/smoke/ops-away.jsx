// Operator Summary, taking it away: the Report menu, the Scratchboard's cards and an investigation's item.
import { renderToString } from 'react-dom/server'
import { REPORTS, comparedWith, problemCard, problemCards } from '../src/lib/opsOut.js'
import { decodeOpsLink } from '../src/lib/opsLink.js'
import TakeAway, { TakeRows } from '../src/pages/opsum/TakeAway.jsx'
import { report } from './ops-report.js'
import { ctxOf } from './ops-shell.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const oom = report.problems[1]

export default function checks(check) {
  check('ops away: the button and the menu of a capture', () => {
    has(html(<TakeAway ctx={ctxOf()} problem={null} />), 'Report', 'aria-haspopup="menu"')
    const s = html(<TakeRows ctx={ctxOf()} problem={null} />)
    has(s, 'The whole capture', 'Copy as a case note', 'Copy the request for what is missing', 'Report, Markdown', 'Report, PDF', 'Report, JSON', 'Add to an investigation', '3 cards on the Scratchboard, one per problem',
      '/api/opsummary/report?src=dump%3A12&cluster=pxc%2FPerconaXtraDBCluster%2Fcluster1&format=pdf', 'download')
    not(s, 'This problem', 'This comparison', 'The moment on the timeline')
    return s
  })
  check('ops away: a problem comes first, a moment only on the timeline, a comparison has its own files', () => {
    const p = html(<TakeRows ctx={ctxOf(report, { problem: oom })} problem={oom} />)
    if (!(p.indexOf('This problem') >= 0 && p.indexOf('This problem') < p.indexOf('The whole capture'))) throw new Error('the problem is not first')
    const time = { time: report.capturedAt }
    has(html(<TakeRows ctx={ctxOf(report, { ...time, tab: 'timeline' })} problem={null} />), 'The moment on the timeline')
    not(html(<TakeRows ctx={ctxOf(report, time)} problem={null} />), 'The moment on the timeline')
    const c = html(<TakeRows ctx={ctxOf()} problem={null} vs="dump:13" />)
    has(c, 'This comparison', 'with=dump%3A13&format=pdf'); same(c.split('Report, PDF').length - 1, 1, 'one PDF, of the comparison')
    same([comparedWith('#diagnose/k8s-dump?src=dump:12&vs=dump:13'), comparedWith('#diagnose/k8s-dump?src=dump:12&vs=ask'), comparedWith('#diagnose/k8s-dump?src=dump:12'), comparedWith('#stacks')], ['dump:13', '', '', ''])
    same(REPORTS.map(([f]) => f), ['md', 'pdf', 'json'])
    return p
  })
  check('ops away: a problem as a card with its next steps', () => {
    const c = problemCard(report, oom)
    same([c.type, c.title], ['checklist', 'pxc/cluster1: cluster1-pxc-1 is killed for memory, again and again'])
    const steps = c.state.items.map((i) => i.text)
    same(steps.length, 3, 'two steps and one thing to ask for')
    has(steps[0], 'Set memory in the custom resource.', 'is put back.', 'kubectl -n pxc patch pxc cluster1'); has(steps[2], 'Ask for: ', '--previous')
    if (c.state.items.some((i) => i.done || /\n/.test(i.text))) throw new Error('a step is done, or has two lines')
    const back = decodeOpsLink(`#${c.back.hash}`)
    same([back.src, back.problem], ['dump:12', oom.id], 'the way back')
    same(problemCards(report, report.problems).length, 3)
    has(problemCard(report, { id: 'x', title: 'y', cluster: 'nowhere' }).state.items[0].text, 'Read its evidence')
    has(problemCard(report, { id: 'x', title: 'y', next: [{ title: 'Do', cmd: 'a\nb' }] }).state.items[0].text, 'Do. (2 commands')
    return steps.join('\n')
  })
}
