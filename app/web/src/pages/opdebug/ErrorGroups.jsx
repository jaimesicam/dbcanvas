import { useState } from 'react'
import { errorRows, shortController, nameOf, plural } from '../../lib/opdPasses.js'
import { Time, useTimeZone } from '../../lib/time.js'
import { FindCode, Section, linkCls } from './passBits.jsx'

// ErrorGroups: the errors of the passes, one row for each message with its variable parts removed.
//   ctx, onShow(group)  shows the passes of a group in the list

const FEW = 5

export default function ErrorGroups({ ctx, onShow }) {
  useTimeZone()
  const [all, setAll] = useState(false)
  const rows = errorRows(ctx.errors)
  if (!rows.length) return null
  return (
    <Section id="opd-errors" title="Errors" sub="The same message with another name, number or address in it counts as one. Newest first.">
      <ul>
        {(all ? rows : rows.slice(0, FEW)).map((g) => (
          <li key={g.key} className="border-b border-border/60 px-4 py-2.5 last:border-b-0">
            <div className="flex items-start gap-3 text-xs">
              <span className="min-w-0 flex-1 font-mono text-[11px] leading-[18px] text-danger [overflow-wrap:anywhere]"><span className="mr-1.5 font-sans font-semibold">Error</span>{g.text}</span>
              <span className="shrink-0 font-mono text-fg" title={plural(g.count, 'time')}>×{g.count.toLocaleString('en-US')}</span>
            </div>
            <div className="mt-1 flex flex-wrap items-baseline gap-x-3 gap-y-1 text-[11px] text-muted">
              {g.count > 1 ? <span>First <Time at={g.first} format="time" />, last <Time at={g.last} format="time" /></span> : <span>Once, at <Time at={g.last || g.first} format="time" /></span>}
              {g.step && <span>in <span className="text-fg">{g.step}</span></span>}
              {g.controller && <span title={g.controller}>{shortController(g.controller)}{g.object ? ` · ${nameOf(g.object)}` : ''}</span>}
              <span className="ml-auto flex flex-wrap items-baseline gap-3">
                {onShow && <button type="button" className={linkCls} onClick={() => onShow(g)}>Show the passes</button>}
                {g.file && g.line
                  ? <button type="button" className={linkCls} onClick={() => ctx.goto({ file: g.file, line: g.line, func: g.func })}>Open the code</button>
                  : <FindCode ctx={ctx} line={g.sample} label="Find the code" />}
              </span>
            </div>
          </li>
        ))}
      </ul>
      {rows.length > FEW && <button type="button" onClick={() => setAll(!all)} className={`${linkCls} px-4 py-2`}>{all ? 'Show fewer' : `Show ${rows.length - FEW} more`}</button>}
    </Section>
  )
}
