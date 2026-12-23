import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'

// Small parts the panes share.

// WORDS is a toolbar button's text: with less room its icon and title stand for it.
export const WORDS = 'max-[1700px]:sr-only'

export const selectCls = `${inputCls} w-auto py-1 text-xs`
export const boxCls = `${inputCls} py-1 text-xs`

export function CopyButton({ text, title = 'Copy' }) {
  const [done, setDone] = useState(false)
  return (
    <button title={title} disabled={!text}
      onClick={async () => { try { await navigator.clipboard.writeText(text) } catch { /* */ } setDone(true); setTimeout(() => setDone(false), 1200) }}
      className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40">
      {done ? <Icon.Check size={13} /> : <Icon.Copy size={13} />}
    </button>
  )
}

export function Spinner() {
  return <span className="h-2.5 w-2.5 animate-spin rounded-full border-2 border-surface2 border-t-primary" />
}
