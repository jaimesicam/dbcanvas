// Operator Summary, "Is it still true?": a cluster DBCanvas runs, one it does not, one built again, one problem alone.
import { renderToString } from 'react-dom/server'
import { ByScript, StillRows, StillView, stillCount } from '../src/pages/opsum/StillTrue.jsx'
import { AT } from './ops-report.js'
import { ctxOf } from './ops-shell.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const noop = () => {}

const rows = [
  { problem: 'oom-1', title: 'cluster1-pxc-1 is killed for memory', severity: 'critical', test: 'pod-reason', looks: 'The containers of pod cluster1-pxc-1.', answer: 'still', then: 'CrashLoopBackOff, 14 restarts', now: 'CrashLoopBackOff, 61 restarts', say: 'It is still CrashLoopBackOff: 61 restarts now, 14 in the capture; it last ended OOMKilled, 3 min ago.' },
  { problem: 'backup', title: 'No backup has succeeded since 19 Dec', severity: 'critical', answer: 'changed', then: 'not there', now: 'last success 3 days ago', say: 'Secret s3-backup-creds is there now, made 3 h 20 min ago, and no backup has run yet.' },
  { problem: 'tls', title: 'TLS expires and nothing will renew it', severity: 'warning', answer: 'fixed', then: '12 days left', now: '12 days left, its issuer is ready', say: 'Issuer cluster1-pxc-issuer is there and ready, so it will be renewed: 12 days left.' },
  { problem: 'x', title: 'Another', severity: 'note', answer: 'unknown', then: '', now: '', say: 'Cannot tell: no single look at the cluster answers this one.' },
]
const report = { how: 'live', live: 'live:3/f1', label: 'lab · K3D', same: 'same', note: '', notes: [], checkedAt: AT, rows }
const lab = { src: 'live:3/f1', label: 'lab · K3D', same: 'same', say: "It is the capture's cluster: pxc/cluster1 has the same uid." }
const script = { script: '#!/bin/bash\nlook 1 pod get pods', name: 'still-true.sh', problems: 3, left: ['Another'], asksDatabases: true }
const view = (ctx, more = {}) => html(<StillView ctx={ctx} data={{ clusters: [lab], best: lab.src, problems: 4 }} live={lab.src} setLive={noop} onCheck={noop} onScript={noop} onRead={noop} {...more} />)

export default async function checks(check) {
  check('ops still: a running cluster, every answer a word and not a colour alone', () => {
    const h = view(ctxOf(), { report })
    has(h, 'This cluster is running in DBCanvas', 'Still true', 'Changed', 'Fixed', 'Cannot tell', '61 restarts', 'In the capture', 'Check again', 'Asked on lab · K3D', '1 still true · 1 changed · 1 fixed · 1 cannot tell', 'Take a new capture')
    not(h, 'undefined', 'null', 'Take note')
    return 'ok'
  })
  check('ops still: before the first check, while asking, and when it fails', () => {
    has(view(ctxOf()), 'Check now')
    has(view(ctxOf(), { busy: true }), 'Asking…', 'aria-busy="true"')
    has(view(ctxOf(), { error: 'lab does not answer: the connection was refused' }), 'does not answer', 'Try again', 'role="alert"')
    return 'ok'
  })
  check('ops still: a customer\'s cluster is asked by a script and a paste', () => {
    const h = view(ctxOf(), { data: { clusters: [], best: '', problems: 3 }, live: '' })
    has(h, 'DBCanvas does not run this cluster', 'By a script', 'Paste all of its output here', 'Write the script', '<textarea'); not(h, 'Check now', 'Pick a cluster')
    const s = html(<ByScript ctx={ctxOf()} script={script} onOpen={noop} onRead={noop} />)
    has(s, 'Copy the script', 'Download still-true.sh', 'format=sh', 'bash still-true.sh', '--ask-databases', 'answers it: Another', 'never prints what a Secret holds')
    has(html(<StillView ctx={ctxOf()} data={{ clusters: [], problems: 3 }} live="" report={{ ...report, how: 'paste', label: 'the output of the script', notes: ['The end of the output is missing.'] }} onScript={noop} onRead={noop} />), 'The script ran', 'Take note', 'The end of the output is missing.')
    return 'ok'
  })
  check('ops still: a cluster built again is said to be another one', () => {
    const other = { ...lab, same: 'another', say: 'The capture was taken here, and pxc/cluster1 was built again since: the same name, another cluster.' }
    has(view(ctxOf(), { data: { clusters: [other], best: other.src, problems: 4 }, report: { ...report, same: 'another', note: 'pxc/cluster1 was built again after the capture.' } }), 'was built again since', 'Take note', 'built again after the capture')
    has(view(ctxOf(), { data: { clusters: [{ ...lab, same: 'gone', say: 'It has no pxc/cluster1.' }], best: '', problems: 4 }, live: lab.src }), 'None of the clusters DBCanvas runs', 'It has no pxc/cluster1.')
    return 'ok'
  })
  check('ops still: one problem alone', () => {
    const h = html(<StillRows ctx={ctxOf()} report={report} problem={{ id: 'tls' }} />)
    has(h, 'so it will be renewed', 'Fixed'); not(h, 'OOMKilled')
    has(html(<StillRows ctx={ctxOf()} report={report} problem={{ id: 'new' }} />), 'was not asked the last time')
    if (stillCount([]) !== '') throw new Error('no answers, no words')
    return 'ok'
  })
}
