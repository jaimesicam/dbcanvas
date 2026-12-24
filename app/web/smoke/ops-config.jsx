// Operator Summary, the Configuration tab: the settings judged, the custom resource beside its release's
// cr.yaml, ConfigMaps and what the database reported. ops-config.json is what /lint and /config answered on a
// real capture (a PXC cluster with a buffer pool larger than its limit), and its ConfigMap and settings are
// of two others; the texts are as the server wrote them.
import { renderToString } from 'react-dom/server'
import fx from './ops-config.json'
import ConfigTab, { ConfigBody } from '../src/pages/opsum/ConfigTab.jsx'
import { LintItem, LintPanel, MatrixPanel, ruleGroups } from '../src/pages/opsum/ConfigLint.jsx'
import ConfigMaps, { mapsShown } from '../src/pages/opsum/ConfigMaps.jsx'
import ConfigRows, { rowsShown } from '../src/pages/opsum/ConfigRows.jsx'
import ConfigSettings, { settingsShown } from '../src/pages/opsum/ConfigSettings.jsx'
import { ctxOf } from './ops-shell.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be here`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }

const { lint, config } = fx
const one = config.clusters[0]
const ctx = ctxOf()
const empty = { lints: [], rules: [], matrix: [], read: '' }

const checks = [
  ['each judged setting says what it is, what is better and where it stands', () => {
    const s = html(<LintPanel ctx={ctx} data={lint} />)
    has(s, 'Settings judged', ...lint.lints.map((l) => l.title), 'Better', 'Documentation', `${lint.lints[0].cite.file}:${lint.lints[0].cite.line}`, 'found nothing', 'could not be judged on this capture')
    not(s, 'undefined', 'NaN', '\u2014')
    const open = html(<LintItem ctx={ctx} lint={{ ...lint.lints[0], problem: 'oom-1', severity: 'warning' }} open />)
    has(open, 'Open the problem it belongs to', 'Warning', '<mark', 'Hide the lines')
  }],
  ['the rules are told apart: nothing found, not judged, no such setting', () => {
    const r = (id, state, why) => ({ id, says: `${id}.`, cluster: 'a', state, why })
    const g = ruleGroups([r('a', 'raised'), { ...r('a', 'fine'), cluster: 'b' }, r('b', 'fine'), r('c', 'unjudged', 'No nodes.'), { ...r('c', 'fine'), cluster: 'b' }, r('d', 'none')])
    same([g.fine.map((x) => x.id), g.unjudged.map((x) => [x.id, x.why]), g.none.map((x) => x.id)], [['b'], [['c', ['No nodes.']]], ['d']])
    has(html(<LintPanel ctx={ctx} data={{ ...lint, lints: [] }} />), 'No setting stands out.')
    has(html(<LintPanel ctx={ctx} data={empty} />), 'no setting can be judged')
    has(html(<LintPanel ctx={ctxOf(undefined, { filters: { severity: 'critical' } })} data={lint} />), 'do not pass the filters', 'Clear the filters')
  }],
  ['the custom resource stands beside cr.yaml of its release', () => {
    const mine = lint.lints.filter((l) => l.cluster === one.cluster)
    const s = html(<ConfigRows ctx={ctx} one={one} lints={mine} />)
    has(s, 'What is set', one.compared, 'spec.pxc.resources.limits.memory', 'Changed', 'In the release', `cr.yaml of ${one.release}`)
    not(s, 'undefined', '>spec.pxc.size<')
    has(html(<ConfigRows ctx={ctx} one={one} lints={mine} view="all" />), '>spec.pxc.size<', 'As in cr.yaml', 'Not set here')
    for (const v of ['set', 'absent', 'judged']) if (!rowsShown(one.rows, v, '').length) throw new Error(`no rows in ${v}`)
    if (rowsShown(one.rows, 'absent', '').some((r) => r.state !== 'absent')) throw new Error('a set row among those that are not')
    if (!rowsShown(one.rows, 'judged', 'gracePeriod').length) throw new Error('a search looks past the view')
    has(html(<ConfigRows ctx={ctx} one={one} find="nothing like this" />), 'No setting has “nothing like this” in it.')
  }],
  ['without defaults the values stand alone', () => {
    const rows = one.rows.filter((r) => r.state !== 'absent').map((r) => ({ ...r, state: 'set', default: undefined, from: undefined, lints: undefined }))
    const s = html(<ConfigRows ctx={ctx} one={{ ...one, rows, release: '', doc: '', compared: 'DBCanvas has no defaults for this release, so the values are shown as they are set here.' }} />)
    has(s, 'no defaults for this release', 'spec.pxc.size', 'Set here'); not(s, 'In the release', 'As in cr.yaml')
  }],
  ['a ConfigMap is shown at its lines', () => {
    const m = fx.maps
    const s = html(<ConfigMaps ctx={ctx} one={{ maps: m }} open />)
    has(s, 'ConfigMaps', m[0].obj.name, `>${m[0].parts[0].lines[0].n}<`, 'Open the object')
    same(mapsShown(m, 'no such text').length, 0); same(mapsShown(m, m[0].parts[0].lines[0].t.trim()).length > 0, true)
    has(html(<ConfigMaps ctx={ctx} one={{ maps: [] }} />), 'No ConfigMap of this cluster')
    has(html(<ConfigMaps ctx={ctx} one={{ maps: [{ ...m[0], used: [], parts: [{ ...m[0].parts[0], more: 7 }] }] }} find={m[0].obj.name} />), 'Open the file for the other 7 lines', 'No pod mounts it.')
  }],
  ['what the members reported, and where they differ', () => {
    const s = fx.settings
    has(html(<ConfigSettings ctx={ctx} one={{ settings: s }} view="all" />), 'What the database reported', ...s.pods.map((p) => p.name), s.rows[0].name)
    const odd = { ...s, differ: 1, rows: s.rows.map((r, i) => (i ? r : { ...r, differ: true })) }
    same(settingsShown(odd.rows, 'differ', '').length, 1)
    has(html(<ConfigSettings ctx={ctx} one={{ settings: odd }} />), '1 setting differ', 'differs')
    has(html(<ConfigSettings ctx={ctx} one={{}} />), 'No summary of a running database')
  }],
  ['what the release goes with, and the whole tab', () => {
    const s = html(<MatrixPanel ctx={ctx} data={lint} />)
    has(s, 'Kubernetes it was tested on', '(recommended)', 'Its source'); not(s, 'undefined')
    has(html(<MatrixPanel ctx={ctx} data={{ matrix: [{ cluster: 'a', label: 'a/b', operator: '9.9.9', say: 'Release 9.9.9 is not in DBCanvas\'s support matrix.' }] }} />), 'is not in DBCanvas')
    has(html(<ConfigBody ctx={ctx} data={config} lints={lint.lints} />), 'Find a setting', 'What is set', 'ConfigMaps')
    has(html(<ConfigBody ctx={ctx} data={{ clusters: [one, { ...one, cluster: 'b', label: 'b/two' }] }} />), 'b/two', 'Open the resource')
    has(html(<ConfigBody ctx={ctx} data={{ clusters: [] }} />), 'no configuration to show')
    has(html(<ConfigTab ctx={ctx} />), 'Reading the rules')
  }],
]

export default function all(check) { for (const [name, fn] of checks) check(`ops config: ${name}`, () => fn() || 'ok') }
