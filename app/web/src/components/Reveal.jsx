import { useEffect, useRef } from 'react'

// Reveal.jsx: what a button brought about, scrolled into view when it appears. `of` names the
// result (the answer itself, a job's id, an error's text); each new one is brought into view
// once, so a page the reader has scrolled since stays where it is. Focus stays on the button.

export const motion = () => (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth')

export function Reveal({ of, className = '', children, ...rest }) {
  const ref = useRef(null)
  useEffect(() => {
    const el = ref.current
    if (!of || !el) return
    // As little as shows all of it; one that does not fit shows its beginning.
    const fits = el.offsetHeight < window.innerHeight / 2
    el.scrollIntoView?.({ block: fits ? 'nearest' : 'start', behavior: motion() })
  }, [of])
  if (!of) return null
  // The margins keep it off the edges, and off a bar that sticks to the bottom of the page.
  return <div ref={ref} className={`scroll-mb-44 scroll-mt-4 ${className}`} {...rest}>{children}</div>
}
