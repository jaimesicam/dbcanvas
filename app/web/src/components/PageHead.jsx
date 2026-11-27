// PageHead is a page's title: one h1 and a line saying what the page is for, the same on every
// page (Stacks and the Diagnose workspace draw theirs in the same style). A page that is a canvas
// — Explorer, Scratchboard, Kanban — keeps its full height: its title is there for screen
// readers and the breadcrumb, not drawn (srOnly).
export default function PageHead({ title, subtitle, srOnly = false }) {
  if (srOnly) return <h1 className="sr-only">{title}</h1>
  return (
    <div className="mb-4">
      <h1 className="text-[26px] font-semibold tracking-[-0.02em]">{title}</h1>
      {subtitle && <p className="mt-1 text-[13.5px] text-muted">{subtitle}</p>}
    </div>
  )
}
