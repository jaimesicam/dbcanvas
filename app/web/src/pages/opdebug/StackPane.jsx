import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { Time } from '../../lib/time.js'
import { baseName, shortFunc } from '../../lib/opdMarkers.js'
import { foldFrames, modulesOf, moduleOf, reasonWords } from '../../lib/opdStep.js'

// StackPane is the calls that led here, innermost first. The operator's own are listed; what the
// libraries in between called is one row that opens.
export default function StackPane({ ctx, className = '' }) {
  const { stop, frame, setFrame, live } = ctx
  const frames = stop?.frames || []
  const [open, setOpen] = useState({ of: '', set: new Set() })
  const key = `${ctx.src}|${stop?.n}`
  const opened = open.of === key ? open.set : new Set()
  const toggle = (id) => { const s = new Set(opened); if (!s.delete(id)) s.add(id); setOpen({ of: key, set: s }) }
  const parts = foldFrames(frames)
  const all = parts.filter((p) => !p.own)
  const allOpen = all.length > 0 && all.every((p) => opened.has(p.frames[0].i))
  return (
    <Panel id="stack" title="Stack" className={className} bodyClass="overflow-auto"
      action={stop && <span className="whitespace-nowrap text-[11px] text-muted" title="The goroutine, Go's unit of work, whose calls these are">goroutine {stop.goroutine}</span>}>
      {!frames.length ? <p className="p-3 text-xs text-muted">{stop ? 'No calls were read at this stop.' : ctx.state?.status === 'running' ? 'The operator is running. Its calls are listed when it stops.' : 'The calls that led to a stop are listed here.'}</p> : (
        <>
          <p className="px-3 pt-2 text-[11px] text-muted">
            {live ? 'Stopped' : <>Stop {stop.n} at <Time at={stop.at} format="time" />,</>} {stop.marker?.startsWith('temp:') ? stop.detail : <>{reasonWords(stop)}{stop.detail ? `: ${stop.detail}` : ''}</>}{stop.by ? ` (${stop.by})` : ''}.
          </p>
          {stop.returned?.length > 0 && <p className="break-words px-3 pt-1 text-[11px] text-fg"><span className="text-muted">Returned </span>{stop.returned.map((v) => v.text ?? v.raw ?? '').join(', ')}</p>}
          <ol aria-label="Calls, innermost first" className="py-1">
            {parts.map((p) => {
              if (p.own) return <li key={p.frame.i}><Frame f={p.frame} on={p.frame.i === frame} onPick={setFrame} /></li>
              const id = p.frames[0].i
              // What is selected is always seen, and so is the place it stopped at.
              const shown = opened.has(id) || p.frames.some((f) => f.i === frame) || frames.length === p.frames.length
              return (
                <li key={`f${id}`}>
                  <button type="button" aria-expanded={shown} onClick={() => toggle(id)} className="flex w-full items-center gap-1 px-3 py-1 text-left text-[11px] text-muted hover:bg-surface2 hover:text-fg">
                    <Icon.Chevron size={11} style={{ transform: shown ? 'none' : 'rotate(-90deg)' }} /><span className="min-w-0 truncate">{p.frames.length} {p.frames.length === 1 ? 'call' : 'calls'} in {modulesOf(p.frames)}</span>
                  </button>
                  {shown && <ol>{p.frames.map((f) => <li key={f.i}><Frame f={f} on={f.i === frame} onPick={setFrame} /></li>)}</ol>}
                </li>
              )
            })}
          </ol>
          {stop.cut && <p className="px-3 pb-2 text-[11px] text-muted">More frames were cut: only the innermost {frames.length} were read.</p>}
          {all.length > 1 && <button type="button" className="px-3 pb-2 text-[11px] text-primary hover:underline" onClick={() => setOpen({ of: key, set: allOpen ? new Set() : new Set(all.map((p) => p.frames[0].i)) })}>{allOpen ? 'Only the operator’s own code' : 'Show every call'}</button>}
        </>
      )}
    </Panel>
  )
}

function Frame({ f, on, onPick }) {
  return (
    <button type="button" aria-current={on ? 'true' : undefined} disabled={!f.hasSource && !f.own} onClick={() => onPick(f.i)} title={`${f.name}\n${f.file}:${f.line}${f.hasSource ? '' : '\nIts source is not on the node'}`}
      className={`flex w-full items-baseline gap-2 px-3 py-1 text-left text-xs disabled:cursor-default ${on ? 'bg-primary/15 text-primary' : f.own ? 'text-fg hover:bg-surface2' : 'text-muted hover:bg-surface2 hover:text-fg'} ${f.own ? '' : 'pl-7'}`}>
      <span className={`min-w-0 flex-1 truncate font-mono text-[11px] ${f.own ? 'font-medium' : ''}`}>{shortFunc(f.name)}</span>
      <span className="max-w-[55%] shrink-0 truncate text-[11px] text-muted">{f.hasSource ? `${f.own ? '' : `${moduleOf(f)} `}${baseName(f.file)}:${f.line}` : 'no source'}</span>
    </button>
  )
}
