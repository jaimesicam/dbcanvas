import { useEffect, useId, useRef, useState } from 'react'
import { Button, inputCls } from '../../components/ui.jsx'
import { KINDS, HOW_OFTEN, bare, condProblem, exampleOf, fnId, hitOf, parseHit, placeOf, ruleOf } from '../../lib/opdMarkers.js'

// RuleEditor changes one marker: what it does, when, for which object, how often and what it reads.
// It writes the rule in words as it is changed, and sends it only on Save.
export default function RuleEditor({ marker, object = '', isNew = false, disabled, operator, onSave, onRemove, onClose }) {
  const id = useId()
  const [kind, setKind] = useState(marker.kind || 'stop')
  const [cond, setCond] = useState(marker.cond || '')
  const [only, setOnly] = useState(marker.object || '')
  const [hit, setHit] = useState(() => parseHit(marker.hit))
  const [exprs, setExprs] = useState((marker.exprs || []).join('\n'))
  const [ret, setRet] = useState(!!marker.return)
  const [on, setOn] = useState(!marker.off)
  const first = useRef(null)
  useEffect(() => { first.current?.focus({ preventScroll: true }) }, [])

  const wrong = condProblem(cond)
  const reads = exprs.split('\n').map((s) => s.trim()).filter(Boolean)
  const badRead = reads.find((e) => condProblem(e))
  const next = { ...bare(marker), kind, cond: cond.trim(), object: only.trim(), hit: hitOf(hit), exprs: reads, return: ret, off: !on }
  // Before a function and at its return are two markers: Delve needs an id for each.
  if (marker.func && !marker.file) next.id = fnId(marker.func, ret)
  const badObject = only.trim() && !/^[^/\s]+\/[^/\s]+$/.test(only.trim())
  const save = (e) => { e.preventDefault(); e.stopPropagation(); if (!wrong && !badRead && !badObject && !disabled) onSave(bare(next), marker.id) }
  const label = 'mb-1 block text-xs font-medium text-fg'
  const small = 'mt-1 text-[11px] leading-snug'

  return (
    <form onSubmit={save} aria-label={`Rule of the marker at ${placeOf(marker)}`} className="space-y-3 text-xs"
      onKeyDown={(e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose() } }}>
      {!marker.watch && (
        <fieldset>
          <legend className={label}>What it does</legend>
          <div className="flex flex-wrap gap-1">
            {KINDS.map((k, i) => (
              <label key={k.id} className={`cursor-pointer rounded-lg border px-2 py-1 focus-within:ring-2 focus-within:ring-primary/40 ${kind === k.id ? 'border-primary bg-primary/15 font-medium text-primary' : 'text-muted hover:text-fg'}`}>
                <input ref={i === 0 ? first : undefined} type="radio" name={`${id}k`} className="sr-only" checked={kind === k.id} onChange={() => setKind(k.id)} disabled={disabled} />{k.label}
              </label>
            ))}
          </div>
          <p className={`${small} text-muted`}>{KINDS.find((k) => k.id === kind)?.what}</p>
        </fieldset>
      )}

      <div>
        <label htmlFor={`${id}c`} className={label}>Only when this is true</label>
        <input id={`${id}c`} className={`${inputCls} py-1 text-xs w-full font-mono`} value={cond} disabled={disabled} spellCheck={false} autoComplete="off" onChange={(e) => setCond(e.target.value)}
          placeholder={`pod.Name == "${exampleOf(operator).pod}"`} aria-invalid={!!wrong} aria-describedby={`${id}ch`} />
        <p id={`${id}ch`} className={`${small} ${wrong ? 'text-danger' : 'text-muted'}`}>{wrong || 'A Go expression with the variables of that line. Empty: always.'}</p>
      </div>

      <div>
        <label htmlFor={`${id}o`} className={label}>Only for this object</label>
        <div className="flex gap-1.5">
          <input id={`${id}o`} className={`${inputCls} py-1 text-xs min-w-0 flex-1 font-mono`} value={only} disabled={disabled} spellCheck={false} autoComplete="off" onChange={(e) => setOnly(e.target.value)} placeholder="namespace/name" aria-invalid={!!badObject} />
          {object && only !== object && <Button type="button" variant="outline" size="sm" disabled={disabled} title={`Only in passes over ${object}`} onClick={() => setOnly(object)}>Use {object.split('/').pop()}</Button>}
        </div>
        {badObject && <p className={`${small} text-danger`}>Write it as namespace/name.</p>}
      </div>

      <div>
        <label htmlFor={`${id}h`} className={label}>How often</label>
        <div className="flex gap-1.5">
          <select id={`${id}h`} className={`${inputCls} py-1 text-xs min-w-0 flex-1`} value={hit.how} disabled={disabled} onChange={(e) => setHit({ ...hit, how: e.target.value, n: hit.n > 1 ? hit.n : 2 })}>
            {HOW_OFTEN.map((h) => <option key={h.id} value={h.id}>{h.label}</option>)}
            {hit.how === 'raw' && <option value="raw">{hit.raw}</option>}
          </select>
          {!['every', 'raw'].includes(hit.how) && <input type="number" min="1" aria-label="n" className={`${inputCls} py-1 text-xs w-20`} value={hit.n} disabled={disabled} onChange={(e) => setHit({ ...hit, n: Math.max(1, Math.floor(Number(e.target.value) || 1)) })} />}
        </div>
      </div>

      {!marker.watch && (
        <div>
          <label htmlFor={`${id}e`} className={label}>Read these values</label>
          <textarea id={`${id}e`} rows={Math.min(5, Math.max(2, reads.length + 1))} className={`${inputCls} py-1 text-xs w-full resize-y font-mono`} value={exprs} disabled={disabled} spellCheck={false} onChange={(e) => setExprs(e.target.value)} placeholder={'pod.Name\nsfs.Status.UpdateRevision'} />
          <p className={`${small} ${badRead ? 'text-danger' : 'text-muted'}`}>{badRead ? `${badRead}: ${condProblem(badRead)}` : 'One expression a line. Each is read when it is reached, secrets masked.'}</p>
        </div>
      )}

      <div className="space-y-1">
        {marker.func && !marker.file && <label className="flex items-center gap-2"><input type="checkbox" checked={ret} disabled={disabled} onChange={(e) => setRet(e.target.checked)} /> When the function returns, not when it starts</label>}
        <label className="flex items-center gap-2"><input type="checkbox" checked={on} disabled={disabled} onChange={(e) => setOn(e.target.checked)} /> On</label>
      </div>

      <p className="rounded-lg bg-surface2 px-2 py-1.5 text-[11px] leading-snug text-fg" aria-live="polite">{ruleOf(next)}{on ? '' : ' (off)'}</p>
      <div className="flex flex-wrap items-center gap-1.5">
        <Button type="submit" size="sm" disabled={disabled || !!wrong || !!badRead || !!badObject}>{isNew ? 'Set it' : 'Save'}</Button>
        <Button type="button" size="sm" variant="outline" onClick={onClose}>Cancel</Button>
        {!isNew && <Button type="button" size="sm" variant="ghost" className="ml-auto text-danger" disabled={disabled} onClick={onRemove}>Remove</Button>}
      </div>
    </form>
  )
}
