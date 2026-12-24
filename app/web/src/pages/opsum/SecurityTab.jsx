import { useState } from 'react'
import { At, Cite, CiteLink, Fold, Loaded, Nothing, ObjLink, Panel, Row, Tone, Trust, mono } from './bits.jsx'
import useTab from './useTab.js'

// SecurityTab: certificates with who signed them and what renews them, Secrets by name with everything
// that uses each, and what the operator may do against what its release needs (app/opssecurity.go,
// app/opsrbac.go).

const count = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`
const listed = (l) => (l.length < 2 ? l.join('') : `${l.slice(0, -1).join(', ')} and ${l[l.length - 1]}`)
const Cites = ({ ctx, cites }) => (cites || []).filter((c) => c?.file || c?.claim).map((c, i) => <div key={i} className="mt-2"><Cite ctx={ctx} cite={c} links={false} /></div>)

const CHAIN = { root: ['good', 'Root authority'], self: ['warn', 'Signed by itself'], matches: ['good', 'The authority matches'], names: ['good', 'The name matches'], mismatch: ['bad', 'Another authority'], absent: ['none', 'Issuer not in the capture'] }
const RENEW = { set: ['good', 'Renewed by itself'], none: ['warn', 'Nothing renews it'], unneeded: ['good', 'Need not be renewed'], with: ['none', 'With the one beside it'], unknown: ['none', 'Not known'] }

// passes: does a Secret pass the chips. With a pod or a node set, only what they use is left.
const passes = (ctx, ns, users) => (!ctx.filters.ns || ctx.filters.ns === ns) && (!(ctx.filters.pod || ctx.filters.node) || (users || []).some((u) => ctx.matches(u)))

export function CertRow({ ctx, r }) {
  const [ct, cw] = CHAIN[r.chain.state] || CHAIN.absent
  const [rt, rw] = RENEW[r.renew] || RENEW.unknown
  return (
    <Row>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <span className="font-semibold [overflow-wrap:anywhere]">{r.secret}</span><span className={`${mono} text-muted`}>{r.entry}{r.ca ? ', an authority' : ''}</span>
        <Tone tone={r.tone} className="ml-auto font-medium">{r.left}</Tone>
        <span className="text-xs text-muted">{r.days >= 36500 ? 'the year 9999' : <At ctx={ctx} ms={r.notAfter} format="date" />}</span>
      </div>
      <div className="mt-1 grid gap-x-6 gap-y-1 text-xs min-[900px]:grid-cols-2">
        <div><Tone tone={r.chain.state === 'names' ? r.chain.tone : ct} className="font-medium">{cw}</Tone> <Trust trust={r.chain.trust} /><p className="text-muted">{r.chain.text}</p></div>
        <div><Tone tone={r.renew === 'none' && r.tone === 'good' ? 'none' : rt} className="font-medium">{rw}</Tone>{r.renewAt > 0 && <span className="text-muted">, due <At ctx={ctx} ms={r.renewAt} format="date" /></span>}<p className="text-muted">{r.renewal}</p></div>
      </div>
      {r.namesNote && <p className="mt-1 text-xs"><span className="font-medium">Names:</span> {r.namesNote}</p>}
      <Fold className="mt-1.5 text-xs" title="Details" note={r.names.length ? `covers ${count(r.names.length, 'name')}` : 'names no host'}>
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 text-xs">
          <dt className="text-muted">Subject</dt><dd className="[overflow-wrap:anywhere]">{r.subject || 'none'}</dd>
          <dt className="text-muted">Issuer</dt><dd className="[overflow-wrap:anywhere]">{r.issuer || 'none'}</dd>
          <dt className="text-muted">Valid from</dt><dd><At ctx={ctx} ms={r.notBefore} format="dateTime" /></dd>
          {r.names.length > 0 && <><dt className="text-muted">Names</dt><dd className={`${mono} [overflow-wrap:anywhere]`}>{r.names.join(', ')}</dd></>}
          {r.renewHow && <><dt className="text-muted">Renewal</dt><dd>As read from {r.renewHow}</dd></>}
        </dl>
        <Cites ctx={ctx} cites={[r.cite, ...r.chain.cites, r.renewCite].filter(Boolean)} />
      </Fold>
    </Row>
  )
}

export function Certificates({ ctx, data }) {
  const users = new Map(data.secrets.map((s) => [`${s.ns}/${s.name}`, s.usedBy]))
  const all = data.certs.filter((r) => passes(ctx, r.ns, users.get(`${r.ns}/${r.secret}`)))
  const own = all.filter((r) => !r.system && r.renew !== 'with')
  const copies = all.filter((r) => !r.system && r.renew === 'with')
  const system = all.filter((r) => r.system)
  const row = (r) => <CertRow key={`${r.ns}/${r.secret}/${r.entry}/${r.notAfter}`} ctx={ctx} r={r} />
  return (
    <Panel title="Certificates" sub="Soonest to end first. The days left are counted from the time of the capture." pad={false}>
      <Row className="text-xs"><span className="font-medium">{{ installed: 'cert-manager is here', absent: 'No cert-manager' }[data.certManager.state] || 'cert-manager: not known'}.</span> <span className="text-muted">{data.certManager.text}</span> {(data.certManager.cites || []).slice(0, 1).map((c, i) => <CiteLink key={i} ctx={ctx} cite={c} />)}</Row>
      {own.map(row)}
      {!own.length && <Nothing>{data.certs.length ? 'No certificate passes what the page is set to show.' : 'No certificate is in this capture.'}</Nothing>}
      {copies.length > 0 && <Row><Fold title={count(copies.length, 'authority', 'authorities')} note="copies kept beside the certificates they signed">{copies.map(row)}</Fold></Row>}
      {system.length > 0 && <Row><Fold title={count(system.length, 'certificate')} note="of the Kubernetes cluster itself">{system.map(row)}</Fold></Row>}
    </Panel>
  )
}

const STATE = { present: 'There', absent: 'Absent', unknown: 'Not known' }

export function SecretRow({ ctx, r }) {
  const by = new Map()
  for (const u of r.uses) { const k = `${u.obj.kind}/${u.obj.name}`; if (!by.has(k)) by.set(k, { obj: u.obj, how: [] }); by.get(k).how.push(u) }
  const word = r.noKeys.length > 0 && r.state === 'present' ? 'A key is missing' : STATE[r.state]
  return (
    <Row>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <span className="font-semibold [overflow-wrap:anywhere]">{r.name}</span><span className="text-xs text-muted">{r.kind}{r.optional ? ', optional' : ''}</span>
        <Tone tone={r.tone} className="ml-auto text-xs font-medium">{word}</Tone>
      </div>
      <p className="text-xs text-muted">{r.why}{r.at > 0 && r.state !== 'unknown' && <> <At ctx={ctx} ms={r.at} /></>}</p>
      <Fold className="mt-1 text-xs" title={by.size ? `Used by ${count(by.size, 'object')}` : 'Nothing in the capture uses it'} note={[...by.values()].slice(0, 3).map((u) => u.obj.name).join(', ') + (by.size > 3 ? ` and ${by.size - 3} more` : '')}>
        <ul className="space-y-1 text-xs">
          {[...by.values()].map((u) => <li key={`${u.obj.kind}/${u.obj.name}`}><ObjLink ctx={ctx} obj={u.obj} kind /> <span className="text-muted">{listed([...new Set(u.how.map((h) => h.how + (h.key && !h.how.includes(h.key) ? `, key ${h.key}` : '') + (h.optional ? ' (optional)' : '')))])}</span></li>)}
        </ul>
        <Cites ctx={ctx} cites={r.cites} />
      </Fold>
    </Row>
  )
}

export function Secrets({ ctx, data }) {
  const [show, setShow] = useState('')
  const rows = data.secrets.filter((r) => passes(ctx, r.ns, r.usedBy))
  const is = { missing: (r) => r.tone === 'bad' || r.tone === 'warn', unknown: (r) => r.state === 'unknown' && !r.optional && r.tone === 'none' }
  const bad = rows.filter(is.missing), dim = rows.filter(is.unknown)
  const rest = rows.filter((r) => !is.missing(r) && !is.unknown(r))
  const there = rest.filter((r) => r.state === 'present'), may = rest.filter((r) => r.state !== 'present')
  const pill = (id, label, n) => <button key={id} type="button" aria-pressed={show === id} onClick={() => setShow(id)} className={`rounded-full border px-2.5 py-1 text-xs ${show === id ? 'border-primary/40 bg-primary/10 font-medium' : 'bg-surface text-muted hover:text-fg'}`}>{label} {n}</button>
  const row = (r) => <SecretRow key={`${r.ns}/${r.name}`} ctx={ctx} r={r} />
  const said = show === 'there' ? there : show === 'optional' ? may : show === 'unknown' ? dim : show === 'missing' ? bad : null
  return (
    <Panel title="Secrets" sub={`By name, with what uses each. ${data.notes[0] || ''}`} pad={false}
      action={<div role="group" aria-label="Which Secrets" className="flex flex-wrap gap-1.5">{pill('', 'All', rows.length)}{pill('missing', 'Absent', bad.length)}{pill('unknown', 'Not known', dim.length)}{pill('there', 'There', there.length)}{pill('optional', 'Optional', may.length)}</div>}>
      {said ? <>{said.map(row)}{!said.length && <Nothing>None.</Nothing>}</> : (
        <>
          {bad.map(row)}
          {dim.map(row)}
          {there.length > 0 && <Row><Fold title={`${count(there.length, 'Secret')} ${there.length === 1 ? 'is' : 'are'} there`} note={there.slice(0, 4).map((r) => r.name).join(', ') + (there.length > 4 ? ' and more' : '')}>{there.map(row)}</Fold></Row>}
          {may.length > 0 && <Row><Fold title={`${count(may.length, 'Secret')} ${may.length === 1 ? 'is' : 'are'} optional`} note="what names them works without them">{may.map(row)}</Fold></Row>}
          {!rows.length && <Nothing>{data.secrets.length ? 'No Secret passes what the page is set to show.' : 'Nothing in this capture names a Secret.'}</Nothing>}
        </>
      )}
    </Panel>
  )
}

const inNS = (ns) => (ns ? `in namespace ${ns}` : 'in every namespace')

function Denied({ ctx, d }) {
  return (
    <li>
      <Tone tone={d.now === 'yes' ? 'none' : 'bad'} className="font-medium">{d.now === 'yes' ? 'Was refused, may now' : 'Refused'}</Tone> {d.verb} {d.resource}{d.group ? ` (${d.group})` : ''} {d.ns ? inNS(d.ns) : 'in the whole cluster'}, <span className="text-muted">{count(d.count, 'time')} in the capture. {d.breaks}</span> <CiteLink ctx={ctx} cite={d.cite} />
    </li>
  )
}

export function Operator({ ctx, v }) {
  const must = v.missing.filter((m) => !m.optional), may = v.missing.filter((m) => m.optional)
  const miss = (m) => (
    <li key={`${m.ns}/${m.group}/${m.resource}`}>
      <span className="font-medium">{m.resource}</span>{m.group && <span className="text-muted"> ({m.group})</span>}: it cannot {listed(m.verbs)} {inNS(m.ns)}. <span className="text-muted">{m.breaks}{m.optional ? ` Needed ${m.optional}.` : ''}</span> {m.cites.slice(0, 1).map((c, i) => <CiteLink key={i} ctx={ctx} cite={c} />)}
    </li>
  )
  return (
    <Row>
      <div className="flex flex-wrap items-baseline gap-x-3"><ObjLink ctx={ctx} obj={v.obj}>{v.name}</ObjLink><span className="text-xs text-muted">{v.release}</span><Tone tone={v.tone} className="ml-auto text-xs font-medium">{{ good: 'Has what it needs', bad: 'Lacks permissions', none: 'No judgement' }[v.tone] || 'Take note'}</Tone></div>
      <p className="mt-0.5 text-[13px]">{v.say}</p>
      <p className="text-xs text-muted">It runs as {v.account} and watches {v.all ? 'every namespace' : listed(v.watches)}.{v.source && ` What the release needs: ${v.source}.`}</p>
      {must.length > 0 && <div className="mt-2 text-xs"><h3 className="font-semibold text-danger">What it lacks</h3><ul className="mt-0.5 space-y-1">{must.map(miss)}</ul></div>}
      {v.denied.length > 0 && <div className="mt-2 text-xs"><h3 className="font-semibold">What the API server refused</h3><ul className="mt-0.5 space-y-1">{v.denied.map((d) => <Denied key={`${d.verb}${d.group}${d.resource}${d.ns}`} ctx={ctx} d={d} />)}</ul></div>}
      {v.wild.length > 0 && <div className="mt-2 text-xs"><h3 className="font-semibold text-warning">Rules with a *</h3><ul className="mt-0.5 space-y-1">{v.wild.map((w, i) => <li key={i}><ObjLink ctx={ctx} obj={w.role} kind />: <span className={mono}>{w.rule}</span>. <span className="text-muted">{w.text}</span> <CiteLink ctx={ctx} cite={w.cite} /></li>)}</ul></div>}
      <Fold className="mt-1.5 text-xs" title={v.roles.length ? count(v.roles.length, 'role') : 'No roles'} note={v.roles.map((r) => r.obj.name).join(', ')}>
        <ul className="space-y-1 text-xs">{v.roles.map((r, i) => <li key={i}>{r.gone ? <span className="text-danger">{r.obj.kind} {r.obj.name}, which is not in the capture</span> : <ObjLink ctx={ctx} obj={r.obj} kind />} <span className="text-muted">{r.gone ? '' : `${count(r.rules, 'rule')}, `}by <ObjLink ctx={ctx} obj={r.binding} kind />, {inNS(r.where)}</span></li>)}</ul>
        {may.length > 0 && <><h3 className="mt-2 text-xs font-semibold">Not given, and needed only by some</h3><ul className="mt-0.5 space-y-1 text-xs">{may.map(miss)}</ul></>}
      </Fold>
    </Row>
  )
}

export function SecurityBody({ ctx, data }) {
  return (
    <div className="space-y-3.5">
      <Certificates ctx={ctx} data={data} />
      <Secrets ctx={ctx} data={data} />
      <Panel title="What the operator may do" sub="Its roles against the ones its release brings. An operator that lacks one fails in ways that seldom name it." pad={false}>
        {data.rbac.map((v) => <Operator key={`${v.obj?.ns}/${v.obj?.name}`} ctx={ctx} v={v} />)}
        {!data.rbac.length && <Nothing>No operator is in this capture.</Nothing>}
        {data.denied.length > 0 && <Row><h3 className="text-xs font-semibold">Refused to other accounts</h3><ul className="mt-0.5 space-y-1 text-xs">{data.denied.map((d) => <li key={`${d.account}${d.verb}${d.resource}${d.ns}`} className="flex flex-wrap gap-x-1.5"><span className={mono}>{d.account}</span><ul><Denied ctx={ctx} d={d} /></ul></li>)}</ul></Row>}
      </Panel>
    </div>
  )
}

export default function SecurityTab({ ctx }) {
  const tab = useTab(ctx, 'security')
  return <Loaded tab={tab} what="certificates, Secrets and roles">{(data) => <SecurityBody ctx={ctx} data={data} />}</Loaded>
}
