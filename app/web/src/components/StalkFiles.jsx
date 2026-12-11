import { useEffect, useMemo, useRef, useState } from 'react'
import { Card, Button } from './ui.jsx'
import { readTarGz, suffixOf } from '../lib/tarview.js'

// StalkFiles — every file in a pt-stalk archive, in a viewer: what the file is and how to
// read it, whether this page reads it, and the sample a finding cites, highlighted. Unknown
// files are listed rather than ignored: they are where new rules come from.

const HELP = {
  mysqladmin: 'SHOW GLOBAL STATUS once a second (mysqladmin ext -i1). Counters are cumulative: the page differences consecutive samples, timed by Uptime.',
  processlist: 'SHOW FULL PROCESSLIST once a second, each sample after a TS line.',
  'innodbstatus1': 'SHOW ENGINE INNODB STATUS at the start of the iteration (innodbstatus2 at the end).',
  'innodbstatus2': 'SHOW ENGINE INNODB STATUS at the end of the iteration.',
  'replica-status': 'SHOW REPLICA STATUS once a second, followed by performance_schema replication tables. Seconds_Behind_Source is NULL when the SQL thread is not running.',
  'slave-status': 'SHOW SLAVE STATUS once a second (servers before 8.4).',
  'ps-locks-transactions': 'performance_schema metadata locks and table handles, with the thread that holds or waits for each.',
  transactions: 'information_schema.INNODB_TRX (and its lock rows) once a second. On a large transaction this file can reach gigabytes.',
  'lock-waits': 'Row-lock waits: who waits for whom (sys.innodb_lock_waits).',
  log_error: 'The server error log, followed with tail -f: the first ten lines were written before the capture.',
  variables: 'SHOW GLOBAL VARIABLES at the start.',
  mpstat: 'Per-CPU utilisation once a second (mpstat -P ALL).',
  iostat: 'Per-device I/O once a second (iostat -dx). %util is not saturation on devices that serve requests in parallel; await is.',
  vmstat: 'Run queue, memory, swap in/out and CPU once a second.',
  meminfo: '/proc/meminfo once a second.',
  netstat: 'Sockets with their send and receive queues, once a second.',
  netstat_s: 'Protocol counters (retransmits, resets), once a second.',
  digests: 'performance_schema statement digests at the end of the capture (DBCanvas).',
  digests0: 'performance_schema statement digests at the start of the capture (DBCanvas); the page shows end minus start.',
  trigger: 'Why pt-stalk collected: the trigger that fired, or "collect triggered immediately" for --no-stalk, and the options it ran with.',
  output: 'pt-stalk\'s own messages and the collectors\' errors.',
  'pt-stalk.log': 'pt-stalk\'s log.',
  'capture-errors.log': 'Errors from the DBCanvas capture script.',
  'pt-mysql-summary.out': 'pt-mysql-summary: the server at a glance, taken with the capture.',
  'pt-summary.out': 'pt-summary: the host at a glance.',
}

// The line that starts a sample, by file.
function sampleStart(suffix) {
  if (suffix === 'mysqladmin') return (l) => /\|\s*Variable_name\s*\|/.test(l)
  if (suffix === 'replica-status' || suffix === 'slave-status') return (l) => /_IO_State:/.test(l)
  if (suffix === 'mpstat') return (l) => /^\S+\s+all\s/.test(l)
  if (suffix === 'iostat') return (l) => /^Device\s/.test(l)
  if (suffix === 'vmstat') return (l) => /^\s*\d+\s+\d+\s+\d+/.test(l)
  return (l) => l.startsWith('TS ')
}

const WINDOW = 400

export function useArchive(source) {
  const [arch, setArch] = useState(null) // { files, cut } | { error }
  useEffect(() => {
    setArch(null)
    if (!source) return
    let live = true
    ;(async () => {
      try {
        const url = source.url || (source.archiveId ? `/api/ptstalk/archives/${source.archiveId}/download` : null)
        const blob = source.file || (url ? await (await fetch(url, { credentials: 'same-origin' })).blob() : null)
        if (!blob) return
        const a = await readTarGz(blob)
        if (live) setArch(a)
      } catch (e) { if (live) setArch({ error: e.message || String(e) }) }
    })()
    return () => { live = false }
  }, [source?.file, source?.archiveId, source?.url])
  return arch
}

export default function StalkFiles({ source, readSet, open, onOpen }) {
  const arch = useArchive(source)
  const groups = useMemo(() => {
    if (!arch?.files) return []
    const by = new Map()
    for (const f of arch.files) {
      const s = suffixOf(f.name)
      if (!by.has(s)) by.set(s, [])
      by.get(s).push(f)
    }
    return [...by.entries()].map(([suffix, files]) => ({ suffix, files: files.sort((a, b) => a.name.localeCompare(b.name)) }))
      .sort((a, b) => a.suffix.localeCompare(b.suffix))
  }, [arch])
  if (!source) return null
  return (
    <Card title="Files in this capture" subtitle="Every file pt-stalk wrote, what it is, and whether this page reads it. A finding's evidence opens here at its sample.">
      <div className="p-3 text-xs">
        {!arch && <div className="text-muted">Reading the archive…</div>}
        {arch?.error && <div className="text-danger">Could not read the archive here: {arch.error}</div>}
        {arch?.cut && <div className="mb-2 text-warning">The archive ends early: {arch.cut}</div>}
        {groups.length > 0 && (
          <div className="grid gap-3 md:grid-cols-[220px_1fr]">
            <ul className="max-h-[480px] space-y-0.5 overflow-auto">
              {groups.map((g) => {
                const read = readSet?.has(g.suffix)
                return (
                  <li key={g.suffix}>
                    <button type="button" onClick={() => onOpen({ suffix: g.suffix })}
                      className={`w-full truncate rounded px-1.5 py-0.5 text-left font-mono ${open?.suffix === g.suffix ? 'bg-surface2 text-fg' : 'text-muted hover:text-fg'}`}>
                      {g.suffix}{g.files.length > 1 ? ` ×${g.files.length}` : ''}
                      {!read && <span className="ml-1 font-sans text-[10px] text-muted">(not read)</span>}
                    </button>
                  </li>
                )
              })}
            </ul>
            <div>{open ? <FileView group={groups.find((g) => g.suffix === open.suffix)} target={open} read={readSet?.has(open.suffix)} /> : <div className="text-muted">Pick a file.</div>}</div>
          </div>
        )}
      </div>
    </Card>
  )
}

function FileView({ group, target, read }) {
  const ref = useRef(null)
  const { lines, starts } = useMemo(() => {
    if (!group) return { lines: [], starts: [] }
    const dec = new TextDecoder()
    const isStart = sampleStart(group.suffix)
    const lines = []
    const starts = []
    for (const f of group.files) {
      if (group.files.length > 1) lines.push(`==> ${f.name.split('/').pop()}${f.clipped ? ` (first ${Math.round(f.data.length / 1048576)} MB of ${Math.round(f.size / 1048576)} MB)` : ''} <==`)
      for (const l of dec.decode(f.data).split('\n')) {
        if (isStart(l)) starts.push(lines.length)
        lines.push(l)
      }
    }
    return { lines, starts }
  }, [group])
  // The cited sample's lines, if any.
  const hi = useMemo(() => {
    if (!target?.sample || !starts.length) return null
    const i = target.sample - 1
    if (i < 0 || i >= starts.length) return null
    return [starts[i], i + 1 < starts.length ? starts[i + 1] - 1 : lines.length - 1]
  }, [target, starts, lines.length])
  const [from, setFrom] = useState(0)
  useEffect(() => { setFrom(hi ? Math.max(0, hi[0] - 40) : 0) }, [hi, group])
  useEffect(() => { ref.current?.querySelector('[data-hi="1"]')?.scrollIntoView({ block: 'center' }) }, [from, hi])
  if (!group) return <div className="text-muted">This file is not in the archive.</div>
  const to = Math.min(lines.length, from + WINDOW)
  return (
    <div>
      <div className="mb-1 text-[11px] text-muted">
        <span className="font-mono text-fg">{group.suffix}</span> · {lines.length.toLocaleString()} lines · {starts.length} samples
        {!read && ' · this page does not read this file yet'}
      </div>
      {HELP[group.suffix] && <div className="mb-2 text-[11px] text-muted">{HELP[group.suffix]}</div>}
      {hi && <div className="mb-1 text-[11px] text-warning">Highlighted: sample {target.sample}{target.what ? ' — ' + target.what : ''}</div>}
      <div className="mb-1 flex gap-2">
        <Button size="sm" variant="ghost" disabled={from === 0} onClick={() => setFrom(Math.max(0, from - WINDOW))}>Earlier</Button>
        <Button size="sm" variant="ghost" disabled={to >= lines.length} onClick={() => setFrom(to)}>Later</Button>
        <span className="self-center text-[11px] text-muted">lines {from + 1}–{to}</span>
      </div>
      <pre ref={ref} className="max-h-[420px] overflow-auto rounded bg-surface2 p-2 font-mono text-[11px] leading-snug">
        {lines.slice(from, to).map((l, i) => {
          const n = from + i
          const on = hi && n >= hi[0] && n <= hi[1]
          return <div key={n} data-hi={on && n === hi[0] ? '1' : undefined} className={on ? 'bg-warning/15 text-fg' : 'text-muted'}>{l || ' '}</div>
        })}
      </pre>
    </div>
  )
}
