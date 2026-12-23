import { useEffect, useState } from 'react'
import { askRecipe } from '../../lib/opdDo.js'
import { questionsOf } from '../../lib/opdPasses.js'
import { Section } from './passBits.jsx'

// Questions: the recipes of this operator as the questions they answer. A question opens the Recipes tab at its recipe.
//   ctx, recipes (given by the smoke test)

export default function Questions({ ctx, recipes: given }) {
  const [got, setGot] = useState({ of: '', rows: null, err: '' })
  useEffect(() => {
    if (given || !ctx.src || !ctx.api?.recipes) return undefined
    let over = false
    ctx.api.recipes().then((r) => { if (!over) setGot({ of: ctx.src, rows: questionsOf(r?.recipes || r), err: '' }) }).catch((e) => { if (!over) setGot({ of: ctx.src, rows: [], err: e.message }) })
    return () => { over = true }
  }, [ctx.src]) // eslint-disable-line react-hooks/exhaustive-deps
  const rows = given ? questionsOf(given) : got.of === ctx.src ? got.rows : null
  const open = (id) => { askRecipe(id); ctx.setTab('recipes') }
  return (
    <Section id="opd-questions" title="Start from a question" sub="A recipe sets the markers, makes it happen and says what to expect.">
      {rows === null && <p className="px-4 py-3 text-xs text-muted">Reading the recipes…</p>}
      {rows?.length === 0 && <p className="px-4 py-3 text-xs text-muted">{got.err ? `The recipes could not be read: ${got.err}` : 'There are no recipes for this operator yet.'}</p>}
      <ul>
        {(rows || []).map((r) => (
          <li key={r.id}>
            <button type="button" onClick={() => open(r.id)} title={r.why || undefined} className="flex w-full items-baseline justify-between gap-3 border-b border-border/60 px-4 py-2 text-left text-xs text-fg hover:bg-surface2">
              <span className="min-w-0">{r.q}</span><span className="shrink-0 text-[11px] text-muted">{r.level}</span>
            </button>
          </li>
        ))}
      </ul>
    </Section>
  )
}
