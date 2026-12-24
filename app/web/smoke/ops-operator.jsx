// Operator Summary, the Operator tab. ops-operator-view.json is what the server makes of the real capture
// ospxc-broken1 (PXC operator 1.20.0, a member in a crash loop); ops-operator-code.json the code of its first
// message. TestOpsOperatorSmokeData writes both.
import { renderToString } from 'react-dom/server'
import code from './ops-operator-code.json'
import view from './ops-operator-view.json'
import { barsOf, messageParts, operatorNames, releaseText, shownGroups } from '../src/lib/opsOperator.js'
import OperatorCode, { CodeBody } from '../src/pages/opsum/OperatorCode.jsx'
import { MessageRow, Owned, Passes, Unserved } from '../src/pages/opsum/OperatorParts.jsx'
import OperatorTab, { Messages, OperatorView } from '../src/pages/opsum/OperatorTab.jsx'
import { ctxOf } from './ops-shell.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }

const ctx = { ...ctxOf(), matches: () => true }
const op = view.operators[0]
const g = (id, level, count, last, more) => ({ id, level, count, last, first: 1, message: id, ...more })

const checks = [
  ['which messages are shown, and in what order', () => {
    const l = [g('a', 'error', 2, 5), g('b', 'warn', 9, 3), g('c', 'info', 50, 9, { ongoing: true }), g('d', 'info', 80, 8, { obj: { kind: 'Pod', name: 'x1' } })]
    const ids = (how, m) => shownGroups(l, how, m).map((x) => x.id).join('')
    same([ids(), ids({ view: 'errors' }), ids({ view: 'all' }), ids({ view: 'all', sort: 'count' }), ids({ view: 'all', sort: 'last' }), ids({ view: 'all', text: 'X1' })], ['abc', 'ab', 'abcd', 'dcba', 'cdab', 'd'])
    same(ids({ view: 'all' }, (o, sev) => sev === 'critical'), 'a', 'the chips')
    same(barsOf([0, 1, 100]), [0, 12, 100]); same(barsOf([0, 0]), [0, 0])
    same(messageParts('pod <name>-pxc-<n> x').map((p) => p.t), ['pod ', '<name>', '-pxc-', '<n>', ' x'])
    same([releaseText({ version: '1.20.0' }), releaseText({ commit: 'a87fb672f34a5346' }), releaseText(null)], ['release 1.20.0', 'commit a87fb672f34a', ''])
    same(operatorNames([{ label: 'A', obj: { ns: 'x', name: 'p1' } }, { label: 'A', obj: { ns: 'y', name: 'p2' } }, { label: 'B' }]), ['A · x', 'A · y', 'B'])
    same(operatorNames([{ label: 'A', obj: { ns: 'x', name: 'p1' } }, { label: 'A', obj: { ns: 'x', name: 'p2' } }]), ['A · p1', 'A · p2'])
  }],
  ['the whole tab on a real capture', () => {
    const s = html(<OperatorView ctx={ctx} data={view} />)
    has(s, 'Percona Operator for MySQL (PXC) 1.20.0', 'has failed the same pass for ospxc', 'It looks at the namespace default only.', 'Operator log, grouped', 'is in CrashLoopBackOff state', 'Open the code that writes it', 'every 2 s, still so at the capture',
      'Stack trace, from pkg/controller/pxc/upgrade.go:517', 'What it manages', 'PerconaXtraDBCluster', 'Show the error')
    not(s, 'undefined', 'NaN', 'null')
    return s
  }],
  ['the tab asks first', () => has(html(<OperatorTab ctx={ctx} />), "Reading the operator's log…")],
  ['no operator, no log, nothing wrong', () => {
    has(html(<OperatorView ctx={ctx} data={{ operators: [], unserved: [], note: 'There is no operator in this capture.' }} />), 'There is no operator in this capture.')
    const none = { ...op, obj: null, code: null, groups: [], passes: [], passNote: '', owns: [], health: [] }
    has(html(<OperatorView ctx={ctx} data={{ operators: [none], unserved: [] }} />), 'There is no log of this operator', 'holds no resource that this operator manages')
    const calm = html(<Messages ctx={ctx} op={{ ...op, groups: [g('Starting workers', 'info', 3, 5)] }} />); has(calm, 'Nothing failed, and nothing still comes back.', 'Show every message, 1 more')
    same(html(<Passes ctx={ctx} op={none} onGroup={() => {}} />), '')
    has(html(<Owned ctx={{ ...ctx, matches: () => false }} op={op} />), 'Nothing it manages passes the chips')
  }],
  ['two operators, and a resource nobody looks after', () => {
    const u = { obj: { kind: 'PerconaXtraDBCluster', ns: 'shop', name: 'cluster1' }, why: 'not-watched', trust: 'recorded', text: 'It does not look at the namespace shop.', next: { title: 'Let the operator look there', cmd: 'kubectl -n ops set env' }, cites: [] }
    has(html(<OperatorView ctx={ctx} data={{ operators: [op, { ...op, id: 'b', label: 'CloudNativePG' }], unserved: [u] }} />), 'aria-pressed="true"', 'CloudNativePG', 'Resources no operator looks after')
    has(html(<Unserved ctx={ctx} rows={[u]} />), 'kubectl -n ops set env', 'Recorded', 'Copy the command')
  }],
  ['the code behind a message, and why there is none', () => {
    const s = html(<CodeBody ctx={ctx} code={code} />)
    has(s, `${code.file}:${code.line}`, '<mark', 'percona/percona-xtradb-cluster-operator, release 1.20.0', 'https://github.com/percona/percona-xtradb-cluster-operator/blob/v1.20.0/', 'Open in the Operator debugger')
    const no = html(<CodeBody ctx={ctx} code={{ ...code, found: false, places: [], lines: [], note: 'The source could not be downloaded from github.com: no route.' }} />)
    has(no, 'could not be downloaded', `${code.file}:${code.line}`); not(no, 'Open on GitHub')
    const row = op.groups[0]
    has(html(<OperatorCode ctx={ctx} op={{ ...op, code: { ...op.code, have: false } }} g={row} />), 'Fetching the source of percona/percona-xtradb-cluster-operator, release 1.20.0, from GitHub.')
    has(html(<MessageRow ctx={ctx} op={op} g={{ ...row, count: 1, backoff: '', stack: null, frame: null }} top={9} />), 'once, ')
    return s
  }],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, operator: ${name}`, () => fn() || 'ok') }
