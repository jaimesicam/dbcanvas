import { createContext, useContext, useState } from 'react'
import { nudgeHandoff } from '../lib/handoff.js'
import { statesAddress } from '../lib/k8sHandoff.js'

// ShowInStates: a link from another page to an object in Kubernetes States, at a moment when one is
// given. StatesSource says once for a page which cluster or capture its objects are of: { src }, or
// { find } for one that has to be brought there first (an archive this page only read), which
// resolves to the source.
const Source = createContext(null)
export const StatesSource = Source.Provider

const HINT = 'Show it in Kubernetes States: what it says of itself, why, and what it belongs to.'
const LOOK = 'whitespace-nowrap text-[11px] font-medium text-primary hover:underline disabled:opacity-60'

export function ShowInStates({ src, kind, ns = '', name, tab = '', at = 0, view = '', label = 'Show it in States', className = '' }) {
  const page = useContext(Source)
  const [say, setSay] = useState('')
  const from = src || page?.src
  if (kind !== undefined && !(kind && name)) return null
  if (!from && !page?.find) return null
  const address = (s) => statesAddress({ src: s, kind, ns, name, tab, at, view })
  if (from) return <a href={address(from)} title={HINT} className={`${LOOK} ${className}`} onClick={(e) => { e.stopPropagation(); setTimeout(nudgeHandoff, 50) }}>{label}</a>
  const go = async (e) => {
    e.stopPropagation()
    setSay('Opening…')
    try { location.hash = address(await page.find()); setSay('') } catch (x) { setSay(x.message) }
  }
  return <button type="button" title={HINT} disabled={say === 'Opening…'} className={`${LOOK} ${className}`} onClick={go}>{say || label}</button>
}
