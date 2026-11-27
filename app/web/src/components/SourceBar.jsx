// SourceBar — where a diagnostic tool's input comes from, chosen once at the top: a live node,
// a whole stack, or a file uploaded from your machine. The tools under it (Log, Stalk and FTDC
// Summary, Packet Inspector, Core Dump Analyzer, Operator Summary) read the same choice instead of
// each asking in its own way. The bar picks the kind; what belongs to the kind (the target picker,
// the upload button) is the caller's, rendered beside it.
//
// sources is the kinds this tool takes, in order, e.g. ['node', 'upload']: a tool that cannot
// read a whole stack does not offer it.

export const SOURCE_KINDS = {
  node: { label: 'Live node', hint: 'Read it from a running node now' },
  stack: { label: 'Stack', hint: 'Every node of a stack, together' },
  upload: { label: 'Upload', hint: 'A file from your machine — from a server DBCanvas has never seen' },
}

export function SourceBar({ sources = ['node', 'stack', 'upload'], value, onChange, children, label = 'Source' }) {
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-xl border bg-surface px-3 py-2">
      <span id="source-bar-label" className="text-xs font-semibold text-muted">{label}</span>
      <div role="radiogroup" aria-labelledby="source-bar-label" className="inline-flex rounded-[10px] border bg-fg/[0.03] p-[3px]">
        {sources.map((k) => {
          const on = value === k
          return (
            <button key={k} type="button" role="radio" aria-checked={on} title={SOURCE_KINDS[k]?.hint}
              onClick={() => onChange(k)}
              onKeyDown={(e) => {
                if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return
                e.preventDefault()
                const step = e.key === 'ArrowRight' ? 1 : -1
                const i = (sources.indexOf(k) + step + sources.length) % sources.length
                onChange(sources[i])
                const btns = e.currentTarget.parentElement.querySelectorAll('[role="radio"]')
                btns[i]?.focus()
              }}
              tabIndex={on || (!sources.includes(value) && k === sources[0]) ? 0 : -1}
              className={`h-[26px] rounded-[7px] px-2.5 text-xs ${on ? 'bg-primary-soft font-semibold text-primary' : 'text-muted hover:text-fg'}`}>
              {SOURCE_KINDS[k]?.label || k}
            </button>
          )
        })}
      </div>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">{children}</div>
    </div>
  )
}
