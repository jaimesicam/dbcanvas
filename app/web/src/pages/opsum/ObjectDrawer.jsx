import { useEffect, useId, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { ageText, count, n0, pluralKind, sameRef } from '../../lib/opsFind.js'
import { resourceOf } from '../../lib/k8sHandoff.js'
import { FileView, readLines, tool } from './FileDrawer.jsx'
import { At, Cmd, Failed, Fold, LinkText, Nothing, ObjLink, Severity, Tone, Waiting, linkCls, mono } from './bits.jsx'
import useTab from './useTab.js'

// ObjectDrawer: one object with all that the capture knows of it.
//   { ctx, obj: { kind, ns, name, container }, n }    container opens its log; a new n does so again

const NOUN = { serves: 'sends traffic to', 'made by': 'was asked for by' }
const BACK = { 'runs on': 'runs here', mounts: 'mounts it', uses: 'uses it', selects: 'selects it', serves: 'sends traffic to it', manages: 'manages it', 'made by': 'was made for it', 'acts on': 'acts on it' }

function Rel({ ctx, r, back = false }) {
  return (
    <li className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 py-1 text-xs">
      {r.how && <span className="w-28 shrink-0 text-muted">{back ? BACK[r.how] || r.how : NOUN[r.how] || r.how}</span>}
      <span className="min-w-0 flex-1"><span className="text-muted">{r.obj.kind} </span><ObjLink ctx={ctx} obj={r.obj} />{r.note && <span className="block text-muted">{r.note}</span>}</span>
      {r.absent ? <Tone tone={r.tone}>{r.tone === 'bad' ? 'not there' : 'not in the capture'}</Tone> : r.state && r.state !== '—' && <Tone tone={r.tone}>{r.state}</Tone>}
    </li>
  )
}

const Head = ({ children }) => <h3 className="mb-1 text-xs font-semibold text-muted">{children}</h3>

function List({ ctx, title, rows, back }) {
  const [all, setAll] = useState(false)
  if (!rows.length) return null
  const show = all ? rows : rows.slice(0, 12)
  return (
    <section><Head>{title}</Head>
      <ul className="divide-y">{show.map((r, i) => <Rel key={i} ctx={ctx} r={r} back={back} />)}</ul>
      {rows.length > show.length && <button type="button" className={`${linkCls} mt-1 text-xs`} onClick={() => setAll(true)}>Show all {n0(rows.length)}</button>}
    </section>
  )
}

export function About({ ctx, v }) {
  // Secrets are never listed by the collector: ten lines that say so are one.
  const unknown = v.uses.filter((r) => r.absent && r.tone !== 'bad')
  const uses = v.uses.filter((r) => !(r.absent && r.tone !== 'bad'))
  uses.sort((a, b) => (b.absent ? 1 : 0) - (a.absent ? 1 : 0))
  return (
    <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-3">
      {v.absent && <p className="rounded-lg bg-surface2/60 px-3 py-2 text-[13px]">{v.absent}</p>}
      {v.why && <div className="rounded-lg bg-surface2/60 px-3 py-2 text-[13px]"><p className="font-medium">{ctx.fmt.inZone(v.why)}</p>{v.whyMore && <p className="mt-0.5 text-xs text-muted">{ctx.fmt.inZone(v.whyMore)}</p>}</div>}
      {v.problems.length > 0 && (
        <section><Head>{v.problems.length === 1 ? 'The problem it is part of' : 'The problems it is part of'}</Head>
          <ul className="space-y-1">{v.problems.map((p) => (
            <li key={p.id} className="text-[13px]"><Severity severity={p.severity} />{' '}<LinkText className={linkCls} onClick={() => ctx.openProblem(p.id)}>{p.title}</LinkText>{' '}{p.aside && <span className="text-xs text-muted">marked as expected </span>}{!p.main && <span className="text-xs text-muted">as one of what it touches</span>}</li>
          ))}</ul>
        </section>
      )}
      {v.findings.length > 0 && (
        <section><Head>What was found about it</Head>
          <ul className="space-y-1.5">{v.findings.map((f) => (
            <li key={f.id} className="text-[13px]"><span className="block"><Severity severity={f.severity} />{' '}{ctx.fmt.inZone(f.title)}</span>{f.detail && <span className="block text-xs text-muted">{ctx.fmt.inZone(f.detail)}</span>}
              {(f.evidence || []).filter((e) => e.file).slice(0, 2).map((e, i) => <button key={i} type="button" className={`${mono} mr-3 text-primary hover:underline`} onClick={() => ctx.openFile(e.file, e.line)}>{e.file}{e.line > 0 ? `:${e.line}` : ''}</button>)}</li>
          ))}</ul>
        </section>
      )}
      {v.said.length > 0 && (
        <section><Head>What the operator logged about it</Head>
          <ul className="space-y-1">{v.said.map((g) => (
            <li key={g.id} className="flex gap-2 text-xs"><Tone tone={/error|fatal/i.test(g.level) ? 'bad' : /warn/i.test(g.level) ? 'warn' : 'none'}>{n0(g.count)} ×</Tone><span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{g.message}</span>{g.cite?.file && <button type="button" className={linkCls} onClick={() => ctx.openFile(g.cite.file, g.cite.line)}>Open</button>}</li>
          ))}</ul>
        </section>
      )}
      <List ctx={ctx} title={`What it owns, ${n0(v.below.length)}`} rows={v.below.map((r) => ({ ...r, how: '' }))} />
      <List ctx={ctx} title="What it uses" rows={uses} />
      {unknown.length > 0 && (
        <Fold title={`${n0(unknown.length)} more ${unknown.length === 1 ? 'is' : 'are'} named`} note="without harm, or in a way the capture cannot check">
          <ul className="divide-y">{unknown.map((r, i) => <Rel key={i} ctx={ctx} r={r} />)}</ul>
        </Fold>
      )}
      <List ctx={ctx} title={v.absent ? 'Who names it' : 'What uses it'} rows={v.usedBy} back />
      {v.writers?.length > 0 && (
        <section><Head>Who wrote it, and when last</Head>
          <ul className="divide-y">{v.writers.map((w, i) => (
            <li key={i} className="py-1 text-xs"><span className="flex flex-wrap gap-x-2"><b className="font-medium">{w.manager}</b><span className="text-muted">{w.subresource ? `the ${w.subresource}` : 'the object'}{w.time ? <>, <At ctx={ctx} ms={Date.parse(w.time)} /></> : ''}</span></span>
              {w.fields?.length > 0 && <Fold title={count(w.fields.length + (w.more || 0), 'field')}><p className={`${mono} [overflow-wrap:anywhere]`}>{w.fields.join(', ')}{w.more ? ` and ${n0(w.more)} more` : ''}</p></Fold>}</li>
          ))}</ul>
        </section>
      )}
      {v.facts.length > 0 && (
        <section><Head>As its status says</Head>
          <dl className="grid grid-cols-[minmax(110px,34%)_1fr] gap-x-3 gap-y-1 text-xs">{v.facts.map((f, i) => (
            <div key={i} className="contents"><dt className="text-muted [overflow-wrap:anywhere]">{f.label}</dt><dd className="[overflow-wrap:anywhere]">{f.tone === 'bad' || f.tone === 'warn' ? <Tone tone={f.tone}>{ctx.fmt.inZone(f.value)}</Tone> : ctx.fmt.inZone(f.value)}</dd></div>
          ))}</dl>
        </section>
      )}
    </div>
  )
}

export function Events({ ctx, v }) {
  const [only, setOnly] = useState(false)
  const warn = v.events.filter((e) => e.type !== 'Normal')
  if (!v.events.length) return <Nothing>The capture has no event about it. Kubernetes keeps events for about an hour.</Nothing>
  const list = only ? warn : v.events
  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <p className="flex flex-wrap items-center gap-3 border-b px-4 py-2 text-xs text-muted"><span className="flex-1">Oldest first. Kubernetes keeps events for about an hour, and counts repeats in place of listing them.</span>
        {warn.length > 0 && warn.length < v.events.length && <button type="button" aria-pressed={only} className={tool} onClick={() => setOnly((o) => !o)}>{only ? 'Show all' : `Only the ${count(warn.length, 'warning')}`}</button>}</p>
      <ol>{list.map((e, i) => (
        <li key={i} className="border-b px-4 py-2 text-xs last:border-b-0">
          <span className="flex flex-wrap items-baseline gap-x-2">
            <Tone tone={e.type === 'Normal' ? 'none' : 'warn'} className="font-medium">{e.reason}</Tone>
            <span className="text-muted"><At ctx={ctx} ms={e.first && e.count > 1 ? e.first : e.last} />{e.count > 1 && e.last > e.first && <> to <At ctx={ctx} ms={e.last} />, {n0(e.count)} times</>}</span>
            <span className="flex-1" />
            {e.file && <button type="button" className={linkCls} title={`${e.file}:${e.line}`} onClick={() => ctx.openFile(e.file, e.line)}>In the file</button>}
            {e.last > 0 && <button type="button" className={linkCls} onClick={() => ctx.openTime(e.last)}>On the timeline</button>}
          </span>
          <span className="mt-0.5 block [overflow-wrap:anywhere]">{e.message}</span>
        </li>
      ))}</ol>
    </div>
  )
}

export function Logs({ ctx, v, want }) {
  const [at, setAt] = useState(() => v.log)
  const first = useRef(true)
  useEffect(() => { // a container asked for again, from a link outside
    if (first.current) { first.current = false; return }
    const i = v.logs.findIndex((l) => l.container === want?.container && !l.previous)
    if (i >= 0) setAt(i)
  }, [want?.container, want?.n]) // eslint-disable-line react-hooks/exhaustive-deps
  const l = v.logs[at] || v.logs[0]
  if (!l) return <Nothing>The capture has no log of this pod.</Nothing>
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div role="group" aria-label="Whose log" className="flex shrink-0 flex-wrap gap-1.5 border-b px-3 py-2">
        {v.logs.map((x, i) => (
          <button key={i} type="button" aria-pressed={x === l} onClick={() => setAt(i)} title={[x.init && 'An init container', x.state, x.restarts > 0 && count(x.restarts, 'restart'), x.lines > 0 ? count(x.lines, 'line') : 'no lines', x.error > 0 && `last error at line ${n0(x.error)}`].filter(Boolean).join(' · ')}
            className={`inline-flex h-7 items-center gap-1.5 rounded-full border px-2.5 text-xs ${x === l ? 'border-primary/40 bg-primary/12 font-medium text-fg' : 'text-muted hover:text-fg'}`}>
            <Tone tone={x.tone}>{x.label}</Tone>{x.state && x.tone !== 'good' && x.tone !== 'done' ? <span className="text-muted">{x.state}</span> : null}{!x.lines && <span className="text-muted">empty</span>}
          </button>
        ))}
      </div>
      {l.missing ? (
        <div className="px-4 py-4 text-[13px]"><p>{l.missing}</p>{l.cmd && <><p className="mt-2 text-xs text-muted">On the cluster, while the pod is still there:</p><Cmd ctx={ctx} text={l.cmd} /></>}</div>
      ) : (
        <>
          <p className="shrink-0 px-4 pt-2 text-xs text-muted">{l.error > 0 ? <>Opened at its last error, line {n0(l.error)} of {n0(l.lines)}{l.meaning ? `: ${l.meaning}` : ''}.</> : <>No line of it says that it is an error. Opened at its end.</>}
            {l.label === 'all containers' && ' The collector wrote the lines of every container into one file.'}{' '}
            <button type="button" className={linkCls} onClick={() => ctx.openFile(l.file, l.error || l.lines)}>Open the file</button></p>
          <FileView key={l.file} ctx={ctx} path={l.file} at={l.error ? { line: l.error, n: 1 } : null} startAtEnd={!l.error} what={`the log of ${l.label}`} />
        </>
      )}
    </div>
  )
}

function Yaml({ ctx, v }) {
  const copy = async () => { try { await ctx.copy(await readLines(ctx.api, v.file, v.line, v.end), 'The YAML is copied, without its secret values.') } catch (e) { ctx.notify(`Not copied: ${e.message}`, 'danger') } }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <p className="shrink-0 px-4 pt-2 text-xs text-muted">As written in <button type="button" className={`${mono} text-primary hover:underline`} onClick={() => ctx.openFile(v.file, v.line)}>{v.file}:{v.line}</button>, with the file&rsquo;s own line numbers. Values that may be secret show as ***.</p>
      <FileView ctx={ctx} path={v.file} first={v.line} last={v.end} what="the YAML" extra={<button type="button" className={tool} onClick={copy}><Icon.Copy size={12} aria-hidden="true" />Copy YAML</button>} />
    </div>
  )
}

function Files({ ctx, v }) {
  return <ul className="min-h-0 flex-1 overflow-y-auto">{v.files.map((f) => (
    <li key={f.path} className="border-b px-4 py-2 text-xs last:border-b-0"><button type="button" className={`${linkCls} ${mono} [overflow-wrap:anywhere]`} onClick={() => ctx.openFile(f.path)}>{f.path.split('/').slice(2).join('/') || f.path}</button><span className="block text-muted">{f.what}</span></li>
  ))}</ul>
}

// ObjectView draws an answer of GET object.
export function ObjectView({ ctx, v, want, start }) {
  const uid = useId()
  const tabs = [
    ['about', 'About'], v.file && ['yaml', 'YAML'], ['events', `Events ${n0(v.events.length)}`], v.logs.length > 0 && ['logs', `Logs ${n0(v.logs.length)}`], v.files.length > 0 && ['files', `Files ${n0(v.files.length)}`],
  ].filter(Boolean)
  const [tab, setTab] = useState(() => start || (want?.container && v.logs.length ? 'logs' : 'about'))
  const first = useRef(true)
  useEffect(() => { if (first.current) { first.current = false; return } if (want?.container && v.logs.length) setTab('logs') }, [want?.container, want?.n]) // eslint-disable-line react-hooks/exhaustive-deps
  const row = useRef(null)
  const o = v.obj
  const key = (e) => {
    const by = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    if (!by) return
    e.preventDefault()
    const i = (tabs.findIndex(([id]) => id === tab) + by + tabs.length) % tabs.length
    setTab(tabs[i][0])
    row.current?.querySelectorAll('[role="tab"]')[i]?.focus()
  }
  const chain = v.chain.slice(0, -1)
  const narrow = o.kind === 'Pod' ? ['pod', o.name] : o.kind === 'Node' ? ['node', o.name] : null
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="shrink-0 px-4 pt-3">
        {chain.length > 0 && (
          <nav aria-label="Who owns it" className="mb-1 flex flex-wrap items-center gap-x-1.5 text-xs text-muted">
            {chain.map((r, i) => <span key={i} className="inline-flex items-center gap-1.5">{r.absent ? <span title={r.note}>{r.obj.kind} {r.obj.name}, not in the capture</span> : <>{r.obj.kind} <ObjLink ctx={ctx} obj={r.obj} /></>}<Icon.Chevron size={11} aria-hidden="true" className="-rotate-90" /></span>)}
          </nav>
        )}
        <h2 className="text-sm font-semibold [overflow-wrap:anywhere]"><span className="font-normal text-muted">{o.kind} {o.ns ? `${o.ns}/` : ''}</span>{o.name}</h2>
        <p className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-muted">
          {v.absent ? <Tone tone={v.tone}>{v.tone === 'bad' ? 'Not there' : v.tone === 'good' ? 'Known by name' : 'Not in the capture'}</Tone> : v.state && v.state !== '—' && <Tone tone={v.tone}>{v.state}</Tone>}
          {v.created > 0 && <span title={ctx.fmt.dateTime(v.created)}>{ageText(v.created, v.at, v.least).replace(/( or more)?$/, ' old$1')} at the capture</span>}
          {v.node && <span>on <ObjLink ctx={ctx} obj={{ kind: 'Node', name: v.node }} /></span>}
          {v.note && <span>{v.note}</span>}
        </p>
        <p className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1 text-xs">
          {!v.absent && <button type="button" className={linkCls} title="The same object on the board of Kubernetes States" onClick={() => ctx.openStates(o)}>Open in States</button>}
          {narrow && <button type="button" className={linkCls} aria-pressed={ctx.filters?.[narrow[0]] === narrow[1]} onClick={() => ctx.setFilter(...narrow)}>{ctx.filters?.[narrow[0]] === narrow[1] ? 'Show the whole page again' : `Narrow the page to this ${narrow[0]}`}</button>}
          <button type="button" className={linkCls} onClick={() => ctx.copy(`kubectl get ${resourceOf(o.kind)} ${o.name}${o.ns ? ` -n ${o.ns}` : ''} -o yaml`, 'The command is copied.')}>Copy as kubectl</button>
        </p>
        <div ref={row} role="tablist" aria-label={`${o.kind} ${o.name}`} onKeyDown={key} className="mt-2 flex gap-1 overflow-x-auto border-b">
          {tabs.map(([id, label]) => <button key={id} type="button" role="tab" id={`${uid}-${id}`} aria-controls={`${uid}-panel`} aria-selected={tab === id} tabIndex={tab === id ? 0 : -1} onClick={() => setTab(id)} className={`-mb-px whitespace-nowrap border-b-2 px-2.5 py-1.5 text-xs ${tab === id ? 'border-primary font-semibold text-fg' : 'border-transparent text-muted hover:text-fg'}`}>{label}</button>)}
        </div>
      </div>
      <div role="tabpanel" id={`${uid}-panel`} aria-labelledby={`${uid}-${tab}`} className="flex min-h-0 flex-1 flex-col">
        {tab === 'about' && <About ctx={ctx} v={v} />}
        {tab === 'yaml' && <Yaml ctx={ctx} v={v} />}
        {tab === 'events' && <Events ctx={ctx} v={v} />}
        {tab === 'logs' && <Logs ctx={ctx} v={v} want={want} />}
        {tab === 'files' && <Files ctx={ctx} v={v} />}
      </div>
    </div>
  )
}

export default function ObjectDrawer({ ctx, obj, n = 1 }) {
  const read = useTab(ctx, 'object', { kind: obj.kind, ns: obj.ns, name: obj.name, container: obj.container })
  // While another container is asked for, the object that stands there is the same one.
  const v = read.data && sameRef(read.data.obj, obj) ? read.data : null
  if (!v) return read.error ? <div className="p-4 pt-12"><p className="mb-2 text-sm font-semibold">{obj.kind} {obj.name}</p><Failed error={read.error[0].toUpperCase() + read.error.slice(1) + (/[.?]$/.test(read.error) ? '' : '.')} onAgain={read.again} /><p className="mt-2 text-xs text-muted">The Objects tab lists all {pluralKind(obj.kind)} the capture has.</p></div> : <Waiting>Reading {obj.kind} {obj.name}…</Waiting>
  return <ObjectView ctx={ctx} v={v} want={{ container: obj.container, n }} />
}
