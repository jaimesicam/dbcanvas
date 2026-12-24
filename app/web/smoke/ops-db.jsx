// Operator Summary, the Database tab: members, groups, the two views read together, facts and recovery.
// ops-db.json holds real views, written by TestOpsMysqlViewsForSmoke: a healthy PXC cluster, the same one
// with every member stopped, one with a member killed for memory, and a group of Percona Server.
import { renderToString } from 'react-dom/server'
import fx from './ops-db.json'
import { ctxOf } from './ops-shell.jsx'
import { report } from './ops-report.js'
import { setTimeZoneMode } from '../src/lib/time.js'
import DBCard from '../src/pages/opsum/DBCard.jsx'
import { DBChecks, DBFacts, DBGroups, DBJoins } from '../src/pages/opsum/DBFacts.jsx'
import DBMembers, { dbColumns, dbGroups } from '../src/pages/opsum/DBMembers.jsx'
import DBRecovery, { recoveryText } from '../src/pages/opsum/DBRecovery.jsx'
import DatabaseTab, { DatabaseViews } from '../src/pages/opsum/DatabaseTab.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }

const ctx = ctxOf(report, { tab: 'database' })
const sharded = { cluster: 'm', engine: 'psmdb', title: 'MongoDB m', lead: 'Two shards.', tone: 'good', members: [
  { name: 'm-rs0-0', group: 'rs0', role: 'primary', state: 'PRIMARY', tone: 'good', pod: 'Running, ready', how: 'log', lag: '', pos: '' },
  { name: 'm-rs0-1', group: 'rs0', role: 'secondary', state: 'SECONDARY', tone: 'good', pod: 'Running, ready', how: 'log', lag: '3 s' },
  { name: 'm-cfg-0', group: 'config servers', role: 'primary', state: 'PRIMARY', tone: 'good', pod: 'Running, ready', how: 'log' }] }

const checks = [
  ['a healthy cluster is one good line, and nothing alarms', () => {
    const h = html(<DatabaseViews ctx={ctx} views={[fx.healthy]} />)
    has(h, 'Percona XtraDB Cluster k3d-00', 'The database says', 'Kubernetes says', 'k3d-00-pxc-0', 'Running, ready', 'seqno on disk', 'Normal while it runs', 'If every member stops', 'Show the steps', 'What was compared with Kubernetes')
    not(h, 'Two views read together', 'How to bring it back', 'text-danger')
  }],
  ['a row opens on the lines its state was read from', () => {
    const h = html(<DBMembers ctx={ctx} v={fx.healthy} start="/k3d-00-pxc-1" />)
    has(h, 'aria-expanded="true"', 'Close the evidence of k3d-00-pxc-1', 'Where the state was read', 'became Synced', 'mysqld-error.log:')
  }],
  ['every member down: which one to start from, and the steps', () => {
    const h = html(<DatabaseViews ctx={ctx} views={[fx.down]} />)
    has(h, 'How to bring it back', 'Start from k3d-00-pxc-1.', '131', "kubectl -n default exec k3d-00-pxc-1 -c pxc -- sh -c 'kill -s USR1 1'", 'Copy the command of step 1', 'The long way, by hand', 'Waiting to be started')
    if (h.indexOf('How to bring it back') > h.indexOf('>Members<')) throw new Error('the recovery stands under the members')
    const t = recoveryText(fx.down)
    has(t, 'Recovery of Percona XtraDB Cluster k3d-00', '1. ', "kill -s USR1 1", 'Documentation: https://docs.percona.com/')
    has(html(<DBRecovery ctx={ctx} v={{ ...fx.down, recover: { ...fx.down.recover, from: '' } }} />), 'How to bring it back')
    not(html(<DBRecovery ctx={ctx} v={{ ...fx.down, recover: { ...fx.down.recover, from: '' } }} />), 'Start from .')
  }],
  ['two views read together, with their lines', () => {
    const h = html(<DBJoins ctx={ctx} v={fx.killed} start />)
    has(h, 'Two views read together', 'ospxc-pxc-2', '420M (401 Mi)', 'this is the cause', 'At its next restart', 'Hide the lines', 'OOMKilled')
    const one = html(<DBJoins ctx={{ ...ctx, matches: (r) => r.name === 'ospxc-pxc-2' }} v={fx.killed} />)
    has(one, 'ospxc-pxc-2', 'line'); same(html(<DBJoins ctx={ctx} v={fx.healthy} />), '')
  }],
  ['groups, facts and what was compared', () => {
    has(html(<DBGroups ctx={ctx} v={fx.group} />), '3 members')
    has(html(<DBFacts ctx={ctx} v={fx.group} />), 'Group Replication', 'label is still on k3d-ps-mysql-0', 'not in the capture', 'Ask a replica:', 'Copy the command', 'href="https://docs.percona.com/')
    has(html(<DBChecks ctx={ctx} v={fx.killed} />), 'could not be checked')
    same([html(<DBGroups ctx={ctx} v={{}} />), html(<DBFacts ctx={ctx} v={{}} />), html(<DBChecks ctx={ctx} v={{}} />)], ['', '', ''])
  }],
  ['replica sets and shards stand under their names; chips hide members and say so', () => {
    same(dbGroups(sharded.members).map((g) => [g.name, g.members.length]), [['rs0', 2], ['config servers', 1]])
    has(html(<DBMembers ctx={ctx} v={sharded} />), 'config servers', 'Behind', '3 s')
    const some = html(<DBMembers ctx={{ ...ctx, matches: (r) => r.name === 'k3d-00-pxc-0' }} v={fx.healthy} />)
    has(some, '2 members hidden by the chips'); not(some, '>k3d-00-pxc-1<')
    has(html(<DBMembers ctx={{ ...ctx, matches: () => false }} v={fx.healthy} />), 'The chips at the top hide every member.')
    same(dbColumns([{ cells: [{ label: 'a', value: '1' }, { label: 'b', value: 'x'.repeat(40) }] }, { cells: [{ label: 'a', value: '2' }] }, {}]), ['a'])
  }],
  ['several clusters, none, and while it is read', () => {
    has(html(<DatabaseViews ctx={ctx} views={[fx.healthy, sharded]} />), '2 clusters in this capture', 'MongoDB m')
    has(html(<DatabaseViews ctx={ctx} views={[]} />), 'no database that this page can read')
    has(html(<DatabaseTab ctx={ctx} />), 'Reading the databases')
  }],
  ['the card of the first page draws the same view', () => {
    has(html(<DBCard ctx={{ ...ctx, report: { ...report, db: fx.killed } }} />), 'ospxc-pxc-2', 'Compare the two', 'Recovery steps for this operator')
  }],
]

export default function run(check) {
  for (const [name, fn] of checks) check(`ops db: ${name}`, () => { setTimeZoneMode('utc'); try { return fn() || 'ok' } finally { setTimeZoneMode('local') } })
}
