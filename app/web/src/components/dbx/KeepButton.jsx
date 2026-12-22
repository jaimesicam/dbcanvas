// KeepButton: "Add to notebook" on any page of the Explorer. cell() makes the cell
// (lib/dbxKeep.js), or a promise of it; the button says where it went, or why it did not.
import { useEffect, useRef, useState } from 'react'
import { Button } from '../ui.jsx'
import { addToNotebook } from '../../lib/dbxNotebook.js'

export function KeepButton({ cell, disabled, why, variant = 'subtle', label = 'Add to notebook', title = 'Put this in the open notebook, as it is now' }) {
  const [said, setSaid] = useState(null) // { ok, text }
  const timer = useRef(null)
  const on = useRef(true)
  useEffect(() => { on.current = true; return () => { on.current = false; clearTimeout(timer.current) } }, [])
  const add = async () => {
    let next
    try {
      const to = await addToNotebook(await cell())
      next = { ok: true, text: `Added to ${to.title}` }
    } catch (e) { next = { ok: false, text: `Not added: ${e.message}` } }
    if (!on.current) return
    setSaid(next)
    clearTimeout(timer.current)
    timer.current = setTimeout(() => on.current && setSaid(null), 4000)
  }
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5">
      <Button size="sm" variant={variant} type="button" onClick={add} disabled={disabled} why={why} title={title}>{label}</Button>
      {said && <span role="status" className={`max-w-[260px] truncate text-xs ${said.ok ? 'text-muted' : 'text-danger'}`} title={said.text}>{said.text}</span>}
    </span>
  )
}
