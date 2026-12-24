import { OPS_PATH, decodeOpsLink, encodeOpsLink, NOWHERE } from './opsLink.js'

// opsOut.js: what leaves Operator Summary for another place: the Scratchboard's cards and the addresses of
// the report. Pure functions.

const cut = (s, n) => { const c = [...String(s || '')]; return c.length > n ? `${c.slice(0, n - 1).join('')}…` : c.join('') }
const line = (s) => String(s || '').replace(/\s+/g, ' ').trim()
const stop = (s) => { const t = line(s); return !t || /[.!?:]$/.test(t) ? t : `${t}.` }

// problemCard is a problem as a checklist: what to do, then what to ask for. A command stands in its step,
// on one line, so that it can be copied from there.
export function problemCard(report, p) {
  const cluster = (report?.clusters || []).find((c) => c.id === p.cluster)?.label || (report?.clusters?.length === 1 ? report.clusters[0].label : '')
  const cmd = (s) => { const l = String(s || '').split('\n').map((x) => x.trim()).filter(Boolean); return l.length === 1 ? ` ${l[0]}` : l.length ? ` (${l.length} commands, in the problem)` : '' }
  const steps = [...(p.next || []).map((n) => `${stop([stop(n.title), line(n.text)].filter(Boolean).join(' '))}${cmd(n.cmd)}`), ...(p.ask || []).map((a) => `Ask for: ${stop(a.what)}${cmd(a.cmd)}`)]
  if (!steps.length) steps.push('Read its evidence in Operator Summary.')
  return {
    type: 'checklist',
    title: cut([cluster, line(p.title)].filter(Boolean).join(': '), 120),
    state: { items: steps.map((text, i) => ({ id: `i${i}`, text: cut(text, 600), done: false })) },
    back: { hash: encodeOpsLink({ ...NOWHERE, src: report.src, cluster: report.cluster || '', problem: p.id }).slice(1), label: 'Back to the problem' },
  }
}

export const problemCards = (report, list) => list.map((p) => problemCard(report, p))

// comparedWith is the other capture while two are compared, read from the address; '' otherwise.
export function comparedWith(hash) {
  const vs = String(hash || '').startsWith(OPS_PATH) ? decodeOpsLink(hash)?.vs : ''
  return vs && vs !== 'ask' ? vs : ''
}

export const REPORTS = [
  ['md', 'Report, Markdown', 'With the excerpts and the timeline as a table. For a case, an issue or a wiki.'],
  ['pdf', 'Report, PDF', 'The same, to send or to print.'],
  ['json', 'Report, JSON', 'The problems, their evidence and the timeline, for a program.'],
]
