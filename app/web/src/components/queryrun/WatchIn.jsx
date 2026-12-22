// WatchIn: a running run seen from the Database Explorer. Activity is one server's sessions and who
// blocks whom, with the run's named by card; Across members is its whole cluster side by side.
import { targetKey } from '../../lib/queryrunApi.js'

// watchChoices is one entry for each server of the run and page.
export function watchChoices(cards, targets) {
  const seen = new Map()
  for (const c of cards || []) if (c.stackId && c.nodeId && !c.skip) seen.set(targetKey(c), c)
  const servers = [...seen.entries()].map(([key, c]) => {
    const t = (targets || []).find((x) => targetKey(x) === key)
    return { key, stackId: c.stackId, nodeId: c.nodeId, label: (t && t.label) || c.label }
  })
  return [['activity', 'Activity'], ['members', 'Across members']].map(([page, title]) => ({ page, title, servers }))
}

export function WatchIn({ cards, targets, onWatch }) {
  const groups = watchChoices(cards, targets)
  if (!groups[0].servers.length) return null
  return (
    <select aria-label="Watch in Explorer" value="" className="ui-input w-32 shrink-0 rounded-lg border bg-bg px-2 py-1 text-xs"
      title="Watch this run from the Database Explorer: the sessions on one server, or its cluster's members side by side"
      onChange={(e) => {
        const [page, i] = e.target.value.split(':')
        const s = groups.find((g) => g.page === page).servers[Number(i)]
        onWatch({ v: 1, stackId: s.stackId, nodeId: s.nodeId, page })
      }}>
      <option value="">Watch in Explorer</option>
      {groups.map((g) => (
        <optgroup key={g.page} label={g.title}>
          {g.servers.map((s, i) => <option key={s.key} value={`${g.page}:${i}`}>{s.label}</option>)}
        </optgroup>
      ))}
    </select>
  )
}
