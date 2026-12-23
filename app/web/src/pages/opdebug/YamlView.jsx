import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { selectCls } from '../k8s/bits.jsx'
import { copyText } from '../../lib/dbxApi.js'
import { addressOf, foldManaged, newLines, objectName, textOfReply, yamlLines } from '../../lib/opdValues.js'

// YamlView: one value of the frame as the YAML `kubectl get -o yaml` would print.
// Props: { ctx, frame, live, stamp, where, objects, value, onPick }.
//   objects  the Kubernetes objects of the frame, to choose from
//   value    the one chosen (any value can be read as YAML); the first object when there is none
//   where    names the function: the same value at its previous stop is what changed lines are marked against

export default function YamlView({ ctx = {}, frame, live, stamp, where = '', objects = [], value, onPick }) {
  const v = value || objects[0] || null
  const id = v ? `${stamp}|${v.expr || v.ref}` : ''
  const name = v ? `${where}|${v.expr || v.name}` : ''
  const [read, setRead] = useState({}) // id -> { text } or { err }
  const seen = useRef(new Map()) // name -> [{ id, text }], the last two
  const [all, setAll] = useState(false)
  const [said, setSaid] = useState('')
  useEffect(() => {
    if (!v || !live || read[id]) return undefined
    let on = true
    ctx.call('yaml', addressOf(v, frame)).then((r) => {
      if (!on) return
      const text = textOfReply(r)
      const was = (seen.current.get(name) || []).filter((x) => x.id !== id).slice(-1)
      seen.current.set(name, [...was, { id, text }])
      setRead((p) => ({ ...Object.fromEntries(Object.entries(p).slice(-20)), [id]: { text, was: was[0]?.text || '' } }))
    }).catch((e) => { if (on) setRead((p) => ({ ...p, [id]: { err: e.message } })) })
    return () => { on = false }
  }, [id, live]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!v) return <p className="px-3 py-2 text-xs text-muted">No Kubernetes object was read in this function. Open a value in the tree and choose Read as YAML.</p>
  const got = read[id]
  const options = objects.some((o) => o.expr === v.expr) ? objects : [v, ...objects]
  return (
    <div>
      <div className="flex flex-wrap items-center gap-2 px-3 py-1">
        <select aria-label="Which value to read as YAML" className={`${selectCls} min-w-0 max-w-full flex-1`} value={options.findIndex((o) => o === v || o.expr === v.expr)} onChange={(e) => onPick?.(options[Number(e.target.value)])}>
          {options.map((o, i) => <option key={`${o.expr}${i}`} value={i}>{o.object ? `${o.expr}: ${objectName(o.object)}` : o.expr || o.name}</option>)}
        </select>
        <button type="button" disabled={!got?.text} className="inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-[11px] hover:bg-surface2 disabled:opacity-50"
          onClick={async () => { setSaid((await copyText(got.text)) === false ? 'The browser did not allow copying.' : 'Copied.'); setTimeout(() => setSaid(''), 1500) }}><Icon.Copy size={12} />Copy</button>
        <span role="status" className="text-[11px] text-muted">{said}</span>
      </div>
      {got?.err ? <p role="alert" className="px-3 text-xs text-danger">{got.err}</p>
        : got ? <YamlText text={got.text} was={got.was} all={all} onAll={() => setAll(!all)} />
          : <p role="status" className="px-3 text-xs text-muted">{live ? 'Reading…' : 'It was not read as YAML at that stop.'}</p>}
    </div>
  )
}

// YamlText draws YAML. Lines that were not in `was` are tinted and carry a mark.
export function YamlText({ text, was = '', all = false, onAll }) {
  const { lines, hidden, marks } = useMemo(() => {
    const every = yamlLines(text)
    const f = all ? { lines: every, hidden: 0 } : foldManaged(every)
    return { ...f, marks: newLines(was, String(text || '').replace(/\n$/, '')) }
  }, [text, was, all])
  return (
    <div className="pb-2 font-mono text-[11px] leading-[19px]">
      {lines.map((l) => {
        const on = marks.has(l.n - 1)
        return (
          <div key={l.n} className={`flex pr-3 ${on ? 'bg-primary/10' : ''}`} data-changed={on || undefined}>
            <span className="w-5 shrink-0 text-center text-primary">{on && <><span aria-hidden="true">△</span><span className="sr-only">changed: </span></>}</span>
            <span className="min-w-0 whitespace-pre-wrap break-all">
              {l.indent}<span className="text-muted">{l.dash}</span>
              {l.kind === 'key' ? <><span className="text-fg">{l.key}</span><span className="text-muted">:</span>{l.value && <span className="text-muted">{` ${l.value}`}</span>}</> : <span className="text-muted">{l.value}</span>}
            </span>
          </div>
        )
      })}
      {(hidden > 0 || all) && onAll && <button type="button" onClick={onAll} className="ml-5 font-sans text-primary hover:underline">{all ? 'Leave out managedFields' : `managedFields left out (${hidden} lines). Show them`}</button>}
    </div>
  )
}
