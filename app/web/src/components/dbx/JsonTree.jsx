import { useState } from 'react'

// JsonNode is the collapsible document viewer. Objects and arrays open and close;
// scalars are typed by colour and never truncated into something unreadable.
export function JsonNode({ value, name, depth, defaultOpen = false }) {
  const [open, setOpen] = useState(defaultOpen || depth < 2)
  const isObj = value && typeof value === 'object' && !Array.isArray(value)
  const isArr = Array.isArray(value)
  const label = name !== null && name !== undefined ? <span className="text-primary">{name}: </span> : null

  if (!isObj && !isArr) {
    let cls = 'text-fg'
    let text = String(value)
    if (value === null) { cls = 'italic text-muted'; text = 'null' } else if (typeof value === 'string') { cls = 'text-success'; text = JSON.stringify(value) } else if (typeof value === 'number') cls = 'text-accent'
    else if (typeof value === 'boolean') cls = 'text-warning'
    return <div style={{ paddingLeft: depth * 12 }}>{label}<span className={cls}>{text}</span></div>
  }
  const entries = isArr ? value.map((v, i) => [i, v]) : Object.entries(value)
  return (
    <div style={{ paddingLeft: depth * 12 }}>
      <button onClick={() => setOpen((o) => !o)} className="text-left hover:underline">
        {label}
        <span className="text-muted">
          {open ? (isArr ? '[' : '{') : `${isArr ? `[ ${entries.length} items ]` : `{ ${entries.length} fields }`}`}
        </span>
      </button>
      {open && (
        <>
          {entries.map(([k, v]) => <JsonNode key={k} name={k} value={v} depth={depth + 1} />)}
          <div className="text-muted" style={{ paddingLeft: 0 }}>{isArr ? ']' : '}'}</div>
        </>
      )}
    </div>
  )
}
