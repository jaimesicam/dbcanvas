// ParamsForm: the values of a statement's :name parameters, asked above the result and remembered
// by the tab (tab.params, and tab.paramTypes where a type was picked) for every statement that has
// the name. What a name was run with before, in any tab, is offered from the history.
import { useEffect, useId, useRef, useState } from 'react'
import { Button } from '../ui.jsx'
import { dbxApi } from '../../lib/dbxApi.js'
import { PARAM_TYPES, paramLiteral, paramType, paramTypesFor, paramsIn } from '../../lib/dbxParams.js'

const NULLS = { mongodb: 'null' }

export function ParamsForm({ tab, conn, patch, onRun }) {
  const engine = conn ? conn.engine : 'mysql'
  const box = useRef(null)
  const asked = tab.askParams
  // Run was pressed and a value is missing: the first empty one is where to type.
  useEffect(() => {
    if (!asked || !box.current) return
    const el = [...box.current.querySelectorAll('input')].find((i) => !i.value) || box.current.querySelector('input')
    if (el) el.focus()
  }, [asked])
  const text = (asked && asked.sql) || (engine === 'mongodb' || engine === 'valkey' ? tab.command : tab.sql) || ''
  const names = paramsIn(text, engine)
  const listId = useId()
  const [before, setBefore] = useState({}) // {name: [{value, type}]}, newest first
  const key = names.join(' ')
  const ran = tab.result
  useEffect(() => {
    if (!key) return undefined
    let live = true
    const t = setTimeout(() => dbxApi.paramValues(key.split(' ')).then((d) => { const v = d && d.values; if (live) setBefore(v && typeof v === 'object' ? v : {}) }).catch(() => {}), 250)
    return () => { live = false; clearTimeout(t) }
  }, [key, ran])
  if (!names.length) return null
  const values = tab.params || {}
  const types = tab.paramTypes || {}
  // A value picked from the list comes with the type it was run as.
  const give = (n, v) => {
    const kept = values[n] === v ? null : (before[n] || []).find((x) => x.value === v && x.type)
    patch({ params: { ...values, [n]: v }, ...(kept && !types[n] ? { paramTypes: { ...types, [n]: kept.type } } : {}) })
  }

  const submit = () => {
    // A box left empty is the empty text once the form is run.
    const all = Object.fromEntries(names.map((n) => [n, values[n] === undefined ? '' : values[n]]))
    patch({ params: { ...values, ...all }, askParams: null })
    onRun({ ...((asked && asked.override) || {}), params: { ...values, ...all } })
  }
  return (
    <form ref={box} onSubmit={(e) => { e.preventDefault(); submit() }} aria-label="Parameters"
      className={`flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1.5 border-b px-2 py-1.5 text-xs ${asked ? 'bg-warning/10' : 'bg-surface2/40'}`}>
      <span className="text-muted">{asked ? 'Give these a value to run:' : 'Parameters'}</span>
      {names.map((n) => {
        const type = types[n] || (values[n] === undefined ? 'text' : paramType(values[n]))
        return (
          <label key={n} className="flex items-center gap-1" title={values[n] === undefined && type !== 'null' ? 'No value yet' : `Goes in as ${paramLiteral(values[n], types[n], engine)}`}>
            <span className="font-mono text-warning">:{n}</span>
            {type === 'bool' && types[n] ? (
              <select aria-label={`Value of ${n}`} value={/^(true|1)$/i.test(values[n]) ? 'true' : 'false'} onChange={(e) => patch({ params: { ...values, [n]: e.target.value } })} className="ui-input rounded border bg-bg px-1 py-0.5 text-xs">
                <option value="true">true</option><option value="false">false</option>
              </select>
            ) : (
              <input aria-label={`Value of ${n}`} value={type === 'null' ? '' : values[n] ?? ''} disabled={type === 'null'}
                placeholder={type === 'list' ? '1, 2, 3' : type === 'null' ? NULLS[engine] || 'NULL' : ''}
                list={(before[n] || []).length ? `${listId}${n}` : undefined} onChange={(e) => give(n, e.target.value)}
                className="ui-input w-32 rounded border bg-bg px-1.5 py-0.5 font-mono text-xs outline-none focus:border-primary" />
            )}
            <PastValues id={`${listId}${n}`} values={before[n]} />
            <select aria-label={`Type of ${n}`} value={type}
              onChange={(e) => {
                const t = e.target.value
                patch({ paramTypes: { ...types, [n]: t }, params: t === 'bool' && !/^(true|false)$/.test(values[n]) ? { ...values, [n]: 'true' } : values })
              }}
              className="ui-input rounded border bg-bg px-1 py-0.5 text-[11px] text-muted">
              {paramTypesFor(engine).map((t) => <option key={t.id} value={t.id}>{t.label}</option>)}
            </select>
          </label>
        )
      })}
      <span className="flex-1" />
      {asked && (
        <>
          <Button size="sm" variant="subtle" type="button" title="The text is sent as it is, with the : names in it."
            onClick={() => { patch({ askParams: null }); onRun({ ...(asked.override || {}), asWritten: true }) }}>Run as written</Button>
          <Button size="sm" variant="primary" type="submit" disabled={!tab.connectionId} why="Pick a connection first.">Run with these</Button>
        </>
      )}
    </form>
  )
}

export function PastValues({ id, values }) {
  if (!values || !values.length) return null
  return <datalist id={id}>{values.map((v) => <option key={`${v.type || ''} ${v.value}`} value={v.value}>{v.type ? (PARAM_TYPES.find((t) => t.id === v.type) || {}).label : 'Used before'}</option>)}</datalist>
}
