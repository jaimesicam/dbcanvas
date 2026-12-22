// ByHand.jsx — the By hand tab (spec section 11; mockup board "By hand, all engines"): every
// reader per engine, what it answers, its command, what it prints, the script, and the kit that
// runs them all on a machine without DBCanvas.

import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Card } from '../ui.jsx'
import { ByHandDrawer } from './Sections.jsx'
import { KIT_ENGINES, NEEDS_TEXT } from '../../lib/coreModel.js'
import { kitUrl } from '../../lib/coreApi.js'

const PROC = { any: 'mysqld', mysql: 'mysqld', galera: 'mysqld', postgres: 'postgres', mongodb: 'mongod', valkey: 'valkey-server' }

export function ByHandView({ registry, api, engine: startEngine, reader: startReader, binary, core }) {
  const all = registry?.readers || []
  const engines = useMemo(() => KIT_ENGINES.map((e) => ({ ...e, readers: all.filter((r) => r.engine === e.id) }))
    .filter((e) => e.readers.length > 0 || e.id === 'any'), [all])
  const [eng, setEng] = useState(startEngine || 'mysql')
  const [rid, setRid] = useState(startReader || '')
  useEffect(() => {
    if (startReader) { const r = all.find((x) => x.id === startReader); if (r) { setEng(r.engine); setRid(r.id) } }
  }, [startReader, all.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const cur = engines.find((e) => e.id === eng) || engines[0]
  const readers = cur?.readers || []
  const r = readers.find((x) => x.id === rid) || readers[0]
  const proc = PROC[cur?.id] || 'mysqld'

  const onTabKey = (e, i) => {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return
    e.preventDefault()
    const n = (i + (e.key === 'ArrowRight' ? 1 : engines.length - 1)) % engines.length
    setEng(engines[n].id); setRid('')
    e.currentTarget.parentElement.querySelectorAll('[role="tab"]')[n]?.focus()
  }

  if (!registry) return <p className="text-xs text-muted" role="status">Reading the reader registry…</p>

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <p className="min-w-0 flex-1 text-xs text-muted">
          Everything the page shows comes from a reader: one question, one gdb script that runs without DBCanvas. Take them to a customer’s machine.
        </p>
        <a href={kitUrl(cur?.id)} download className="ui-btn inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium text-fg hover:bg-surface2">
          <Icon.Package size={13} /> Download the {cur?.label || ''} kit
        </a>
      </div>
      <div role="tablist" aria-label="Engine" className="flex flex-wrap gap-1.5">
        {engines.map((e, i) => (
          <button key={e.id} type="button" role="tab" aria-selected={e.id === cur?.id} tabIndex={e.id === cur?.id ? 0 : -1}
            onClick={() => { setEng(e.id); setRid('') }} onKeyDown={(ev) => onTabKey(ev, i)}
            className={`rounded-lg border px-3 py-1.5 text-xs transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40 ${
              e.id === cur?.id ? 'border-primary bg-primary/10 font-semibold text-primary' : 'text-fg hover:bg-surface2'}`}>
            {e.label} <span className="ml-1 text-muted">{e.readers.length}</span>
          </button>
        ))}
      </div>
      <div className="grid gap-3 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)]" role="tabpanel" aria-label={cur?.label}>
        <Card title={`Readers for ${cur?.label || ''}`}>
          <ul className="-m-4 divide-y">
            {readers.map((x) => {
              const checked = (x.versions?.verified || []).length > 0
              const read = (x.versions?.read || []).length > 0
              return (
                <li key={x.id}>
                  <button type="button" aria-pressed={x.id === r?.id} onClick={() => setRid(x.id)}
                    className={`grid w-full grid-cols-[11rem_minmax(0,1fr)] gap-x-3 gap-y-0.5 px-4 py-2 text-left text-xs transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40 ${
                      x.id === r?.id ? 'bg-primary/10' : 'hover:bg-surface2'}`}>
                    <span className="font-mono text-fg">{x.id}</span>
                    <span className="text-fg">{x.title}</span>
                    <span className="text-muted">needs {NEEDS_TEXT[x.needs] || x.needs}</span>
                    <span className={checked ? 'text-success' : read ? 'text-info' : 'text-warning'}>
                      <span aria-hidden="true">{checked ? '✓ ' : read ? '◐ ' : '◇ '}</span>
                      {checked ? `on a real core ${x.versions.verified.join(', ')}` : read ? `read on ${x.versions.read.join(', ')}` : 'from the source'}
                      {checked && read && <span className="text-info"> · read on {x.versions.read.join(', ')}</span>}
                    </span>
                  </button>
                </li>
              )
            })}
            {readers.length === 0 && <li className="px-4 py-3 text-xs text-muted">No reader for this engine yet.</li>}
          </ul>
          <p className="mt-6 text-[11px] text-muted">
            <b className="text-fg">on a real core</b>: run in the lab against a server whose state was known, and the answer matched.{' '}
            <b className="text-fg">read on</b>: the versions whose structures it reads, not each checked against a live server.{' '}
            <b className="text-fg">from the source</b>: written from the server’s code, not yet run.
          </p>
        </Card>
        {r && (
          <Card title={<span className="font-mono">{r.id}</span>} subtitle={r.title}>
            <div className="space-y-3 text-xs">
              {r.question && <p className="text-fg">{r.question}</p>}
              {r.sample && (
                <div>
                  <div className="mb-1 font-medium text-fg">It prints</div>
                  <pre className="overflow-x-auto rounded bg-surface2 p-2 font-mono text-[11px] leading-relaxed">{r.sample}</pre>
                </div>
              )}
              {r.how && <div><div className="mb-0.5 font-medium text-fg">How it finds it</div><p className="text-muted">{r.how}</p></div>}
              {r.absent && r.absent !== '—' && <p className="text-muted"><b className="text-fg">Not in a core:</b> {r.absent}</p>}
              <ByHandDrawer reader={r} api={api} binary={binary || `/usr/sbin/${proc}`} core={core || `core.${proc}.PID`} />
            </div>
          </Card>
        )}
      </div>
      <Card title="On a customer’s machine, without DBCanvas">
        <ol className="grid gap-3 text-xs md:grid-cols-3">
          <li>
            <div className="mb-1 font-medium text-fg">1 · Collect</div>
            <pre className="overflow-x-auto rounded bg-surface2 p-2 font-mono text-[11px]">{`$ sudo ./dbcanvas-core-collect.sh --take\n$ sudo ./dbcanvas-core-collect.sh --core FILE`}</pre>
            <p className="mt-1 text-muted">Takes a live core (or picks up one that is there) and packs it with the binary, its libraries, the build ids and what is beside it (error log, option files with secrets masked, /proc) into one bundle.</p>
          </li>
          <li>
            <div className="mb-1 font-medium text-fg">2 · Read</div>
            <pre className="overflow-x-auto rounded bg-surface2 p-2 font-mono text-[11px]">{`$ tar xf dbcanvas-core-kit-${cur?.id || 'any'}.tar.gz\n$ cd dbcanvas-core-kit-${cur?.id || 'any'}\n$ ./read-core.sh --engine ${cur?.id || 'any'} /usr/sbin/${proc} core.${proc}.PID`}</pre>
            <p className="mt-1 text-muted">One gdb at a time; writes report/report.txt and one JSON per reader.</p>
          </li>
          <li>
            <div className="mb-1 font-medium text-fg">3 · Or bring it back</div>
            <p className="text-muted">Put the core and the bundle’s <code className="font-mono">sysroot/</code> under <code className="font-mono">GDB_MOUNT_ROOT</code> on the DBCanvas host (the core’s <code className="font-mono">beside/</code> as <code className="font-mono">&lt;core&gt;.beside</code> next to it) and point an analysis client at them. The core holds whatever was in memory, passwords included: treat the bundle like the data.</p>
          </li>
        </ol>
      </Card>
    </div>
  )
}

// ByHandStandalone: the By hand view before any core is open (from Take a core's link).
export function ByHandStandalone({ api }) {
  const [registry, setRegistry] = useState(null)
  useEffect(() => {
    let live = true
    api.registry().then((r) => { if (live) setRegistry(r || { readers: [] }) }).catch(() => { if (live) setRegistry({ readers: [] }) })
    return () => { live = false }
  }, [api])
  return <ByHandView registry={registry} api={api} />
}
