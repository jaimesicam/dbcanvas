// Operator debugger: step. The source and the stop are the PXC operator's 1.20.0: smartUpdate of
// pkg/controller/pxc/upgrade.go, lines 193 to 240.
import { renderToString } from 'react-dom/server'
import fixture from './opd-step.json'
import * as M from '../src/lib/opdMarkers.js'
import * as S from '../src/lib/opdStep.js'
import * as K from '../src/lib/opdKeys.js'
import { goFile } from '../src/lib/opdGo.js'
import StepTab, { Divider, SincePane } from '../src/pages/opdebug/StepTab.jsx'
import SourcePane from '../src/pages/opdebug/SourcePane.jsx'
import PassCard from '../src/pages/opdebug/PassCard.jsx'
import StackPane from '../src/pages/opdebug/StackPane.jsx'
import StopStrip from '../src/pages/opdebug/StopStrip.jsx'
import MarkersPane from '../src/pages/opdebug/MarkersPane.jsx'
import RuleEditor from '../src/pages/opdebug/RuleEditor.jsx'

const noop = () => {}
const is = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${w}`) }
const hasNot = (html, ...no) => { for (const w of no) if (html.includes(w)) throw new Error(`should not say ${w}`) }
const text = (el) => renderToString(el).replace(/<!-- -->/g, '')

const FILE = 'pkg/controller/pxc/upgrade.go'
const stop = fixture.stop
const mk = (markers, attached = true) => ({ markers, waiting: [], attached, toggle: noop, save: noop, put: noop, remove: noop, clear: noop, arm: noop })
const markers = [
  { id: `src:${FILE}:216`, kind: 'stop', file: FILE, line: 216, verified: true, hits: 1, cond: 'cr.Name == "cluster1"' },
  { id: `src:${FILE}:227`, kind: 'trace', file: FILE, line: 227, verified: true, hits: 3, exprs: ['pod.Name'] },
  { id: `src:${FILE}:230`, kind: 'once', file: FILE, line: 230, verified: false, message: 'no code at this line' },
  { id: 'fn:client.Update', kind: 'trace', group: 'api', func: 'sigs.k8s.io/controller-runtime/pkg/client.(*client).Update', verified: true, hits: 12 },
]
const state = (over = {}) => ({ status: 'stopped', level: 'step', stop, stops: [{ ...stop, n: 2, at: stop.at - 30000, until: stop.at - 9000 }, stop], markers, groups: { api: true }, viewers: [{ id: 'a', name: 'Ana', you: true }], driver: 'a', skip: ['errors.Wrap'], ...over })
const ctxOf = (over = {}) => ({ src: 'live:1/f1', target: { src: 'live:1/f1', operator: 'pxc', operatorVer: '1.20.0', level: 'step', controllers: fixture.controllers }, state: state(), level: 'step', driving: true,
  call: () => new Promise(noop), send: noop, notify: noop, goto: noop, openStop: noop, stopN: 0, place: { n: 0 }, given: { [FILE]: { content: fixture.source } },
  stop, live: true, frame: 0, setFrame: noop, here: { file: FILE, line: 216 }, mk: mk(markers), run: noop, cursor: { file: FILE, line: 216 }, askLine: { current: null }, ...over })
const pane = (over = {}, props = {}) => text(<SourcePane ctx={ctxOf(over)} tabs={{ open: [FILE], active: FILE }} onTab={noop} onCloseTab={noop} reveal={null} inline={{ file: FILE, lines: { 213: [{ name: 'currentSet', text: 'StatefulSet cluster1-pxc' }] } }} hits={{ files: { [FILE]: { 213: 4 } }, inPass: true }} edit={null} setEdit={noop} {...props} />)

export default async function checks(check) {
  check('opd step: a rule reads as a sentence', () => {
    is(M.ruleOf(markers[0]), 'stop when cr.Name == "cluster1"', 'condition')
    is(M.ruleOf({ kind: 'stop', object: 'default/x', hit: '== 3' }), 'stop · only for default/x · only the 3rd time', 'object and count')
    is(M.ruleOf({ kind: 'trace', return: true, cond: 'err != nil', exprs: ['a', 'b'] }), 'trace when it returns and err != nil · read a, b', 'at the return')
    is(M.ruleOf({ kind: 'stop', watch: 'cr.Status' }), 'stop when this value changes', 'watch')
    is([1, 2, 3, 4, 11, 12, 13, 21, 111, 112].map(M.nth), ['1st', '2nd', '3rd', '4th', '11th', '12th', '13th', '21st', '111th', '112th'], 'ordinals')
    return 'ok'
  })
  check('opd step: hit counts go to Delve and back', () => {
    for (const h of ['', '== 3', '>= 10', '% 5', '<= 4']) is(M.hitOf(M.parseHit(h)), h, `round trip of "${h}"`)
    is(M.hitOf(M.parseHit('> 10')), '>= 11', 'more than ten')
    is(M.hitWords('!= 2'), 'on hit != 2', 'one we do not name')
    return 'ok'
  })
  check('opd step: a condition is checked before it is sent', () => {
    for (const ok of ['', 'a == 1', 'pod.Name == "a=b"', 'x <= 3 && y != nil', 'm["a"] == "("']) is(M.condProblem(ok), '', ok)
    for (const bad of ['a = 1', 'pod.Name == "x', 'f(a', 'a)', 'a ==']) if (!M.condProblem(bad)) throw new Error(`${bad} was accepted`)
    return 'ok'
  })
  check('opd step: a click in the gutter toggles a stop and leaves the sets alone', () => {
    is(M.toggleStop(markers, FILE, 216), { unmark: [markers[0].id] }, 'stop goes')
    is(M.toggleStop(markers, FILE, 227).set[0].kind, 'stop', 'trace becomes a stop')
    is(M.toggleStop(markers, FILE, 227).set[0].exprs, ['pod.Name'], 'and keeps what it reads')
    is(M.toggleStop(markers, FILE, 300), { set: [{ id: `src:${FILE}:300`, kind: 'stop', file: FILE, line: 300 }] }, 'a new one')
    is(M.toggleStop([{ ...markers[3], file: FILE, line: 5 }], FILE, 5).set[0].id, `src:${FILE}:5`, 'a set is not touched')
    is(M.bare(markers[0]).hits, undefined, 'what Delve says is not sent back')
    is(M.shortFunc('github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster).Reconcile.func1'), 'Reconcile.func1', 'closure')
    is(M.shortFunc('sigs.k8s.io/controller-runtime/pkg/internal/controller.(*Controller[go.shape.struct { k8s.io/apimachinery/pkg/types.NamespacedName }]).Start.func2.2'), 'Start.func2.2', 'generic')
    return 'ok'
  })

  check('opd step: a file of 10,000 lines draws only what is on screen', () => {
    const big = Array.from({ length: 10000 }, (_, i) => `\tx${i} := ${i}`).join('\n')
    const html = pane({ given: { 'a.go': { content: big } }, here: { file: 'a.go', line: 9000 }, mk: mk([]) }, { tabs: { open: ['a.go'], active: 'a.go' }, reveal: { file: 'a.go', line: 9000, n: 1 } })
    const drawn = (html.match(/data-line=/g) || []).length
    if (drawn > 70) throw new Error(`${drawn} lines drawn`)
    has(html, 'data-line="9000"', 'height:200000px')
    is(S.linesOnScreen(10000, 0, 600), [0, 42], 'at the top')
    is(S.linesOnScreen(10000, 200000 - 600, 600)[1], 10000, 'at the end')
    is(S.scrollFor(50, 900, 600, 1000), 900, 'a line on screen does not move it')
    return `${drawn} lines`
  })
  check('opd step: the gutter, the values and the count of a line', () => {
    const html = pane({ stop: { ...stop, returned: [{ name: 'err', text: 'nil' }] } })
    has(html, 'aria-label="Line 216, stopped here, stop, armed: stop when cr.Name == &quot;cluster1&quot;, reached once"', 'data-sign="trace armed"', 'data-sign="once unresolved"', 'no code at this line',
      'currentSet = StatefulSet cluster1-pxc', '×4', 'returned err = nil', 'aria-current="step"')
    is((html.match(/data-line="\d+" tabindex="0"/gi) || []).length, 1, 'one line in the tab order')
    return 'ok'
  })
  // The keys are written and read as on the machine of the viewer: these checks run on any.
  const onA = (platform, fn) => {
    const was = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
    Object.defineProperty(globalThis, 'navigator', { value: { platform }, configurable: true })
    try { return fn() } finally { if (was) Object.defineProperty(globalThis, 'navigator', was); else delete globalThis.navigator }
  }
  check('opd step: every way to move has its button and key', () => {
    has(onA('MacIntel', pane), 'F8', 'F10', '⇧F11')
    const html = onA('Linux x86_64', pane)
    has(html, 'Continue', 'Pause', 'Over', 'Into', 'Out', 'To cursor', 'aria-label="To the next API call"', 'aria-label="To the next database call"', 'aria-label="Finish this pass, then run"', 'aria-label="Finish this pass and stop"', 'F8', 'F10', 'Shift+F11')
    const now = { status: 'stopped', pass: stop.pass, driving: true, line: 1 }
    is(K.can('pause', now).ok, false, 'pause while stopped')
    is(K.can('finishRun', { ...now, pass: null }).ok, false, 'finish outside a pass')
    is(K.can('next', { ...now, driving: false }).why, 'Somebody else is driving: take over first', 'a viewer')
    return 'ok'
  })
  check('opd step: keys', () => {
    const e = (key, m = {}) => ({ key, ...m })
    for (const [platform, mod] of [['Linux x86_64', 'ctrlKey'], ['MacIntel', 'metaKey']]) onA(platform, () =>
      is([e('F8'), e('F10'), e('F11'), e('F11', { shiftKey: true }), e('p', { [mod]: true }), e('O', { [mod]: true, shiftKey: true }), e('F', { [mod]: true, shiftKey: true }), e('g')].map((x) => K.opdKey(x)),
        ['continue', 'next', 'stepIn', 'stepOut', 'file', 'func', 'search', 'line'], `actions on ${platform}`))
    is(K.opdKey(e('g'), { typing: true }), '', 'a letter in a field')
    is(K.opdKey(e('F8', { defaultPrevented: true })), '', 'taken by somebody else')
    is(K.gutterKey(e('Enter', { shiftKey: true })), 'rule', 'rule')
    const combos = K.KEYS.filter((k) => !k.here).flatMap((k) => k.on)
    is(new Set(combos).size, combos.length, 'no key twice')
    has(K.opdCommands({ status: 'stopped', driving: true, line: 3 }).map((c) => c.label).join(), 'Go to a file', 'Over')
    hasNot(K.opdCommands({ status: 'running', driving: true }).map((c) => c.id).join(), 'next', 'toApi')
    return 'ok'
  })
  check('opd step: the names of a line are there for the keyboard', () => {
    const names = S.namesIn(goFile(fixture.source), fixture.source.split('\n').findIndex((l) => l.includes('range list.Items')) + 1).map((n) => n.expr)
    if (!names.includes('list.Items') || S.namesIn(goFile(fixture.source), 227).some((n) => !n.name || !(n.col >= 0))) throw new Error(names.join())
    return names.join(' ')
  })

  check('opd step: this pass says what it is for, why, and where it stands', () => {
    const html = text(<PassCard ctx={ctxOf()} />)
    has(html, 'default/cluster1', 'Pod cluster1-pxc-2 changed', '(inferred)', 'pass 214', '7, observed 6', 'has not finished with the latest change', 'initializing', '140 ms', 'aria-current="step"', 'still to come')
    is(S.passSteps(stop.pass, fixture.controllers[0]).map((s) => s.state), ['done', 'done', 'before', 'here', 'todo'], 'states')
    has(text(<PassCard ctx={ctxOf({ stop: { ...stop, pass: null } })} />), 'not stopped inside a reconcile')
    return 'ok'
  })
  check('opd step: the stack folds the libraries and says when it was cut', () => {
    const html = text(<StackPane ctx={ctxOf()} />)
    has(html, 'goroutine 412', 'smartUpdate', 'Reconcile', '4 calls in controller-runtime, Go library', 'More frames were cut: only the innermost 6 were read.')
    hasNot(html, 'reconcileHandler')
    is(S.frameToShow({ ...stop, reason: 'pause', frames: [...stop.frames].reverse().map((f, i) => ({ ...f, i })) }), 4, 'a pause opens on own code')
    is(S.moduleOf({ file: 'mod:github.com/go-logr/logr/v2@v2.0.1/x.go' }), 'logr', 'module')
    return 'ok'
  })
  check('opd step: every stop of the session is there and can be kept', () => {
    const html = text(<StopStrip ctx={ctxOf({ stopN: 2, live: false, stop: { ...stop, n: 2 } })} />)
    has(html, 'Back to now', 'Keep', 'smartUpdate:216', 'now')
    has(text(<StackPane ctx={ctxOf({ live: false })} />), 'Stop 3 at')
    return 'ok'
  })
  check('opd step: the markers panel', () => {
    const html = text(<MarkersPane ctx={ctxOf()} />)
    has(html, 'Markers (4)', 'upgrade.go:216', 'Not armed: no code at this line', 'Writes to the Kubernetes API', 'Stop when a pass returns an error', 'Stop when the operator panics', 'When a value changes', 'Import', 'Export')
    has(text(<MarkersPane ctx={ctxOf({ mk: mk(markers.slice(0, 3), false), state: state({ status: 'watching' }) })} />), 'Markers (3), armed when attached')
    const ed = text(<RuleEditor marker={markers[0]} object="default/cluster1" onSave={noop} onRemove={noop} onClose={noop} />)
    has(ed, 'Only when this is true', 'Only for this object', 'Use cluster1', 'How often', 'Read these values', 'stop when cr.Name')
    return 'ok'
  })
  check('opd step: the columns move, keep a readable width and have presets', () => {
    const c = S.PRESETS[1].cols
    is(S.moveDivider(c, 0, 5).reduce((a, b) => a + b), 100, 'sum')
    is(S.moveDivider(c, 0, -90)[0], 12, 'least')
    is(S.moveDivider(c, 1, 90), [18, 68, 14], 'most')
    is(S.PRESETS.map((p) => S.presetOf(p.cols)), ['read', 'step', 'values'], 'presets')
    has(text(<Divider name="Width" cols={c} which={1} onChange={noop} />), 'role="separator"', 'aria-valuenow="59"', 'tabindex="0"')
    return 'ok'
  })
  check('opd step: tabs of open files', () => {
    let t = { open: [], used: [], active: '' }
    for (let i = 0; i < 14; i++) t = S.openTab(t, `d/${i}.go`)
    is([t.open.length, t.open[0], t.active], [12, 'd/2.go', 'd/13.go'], 'the oldest go')
    is(S.closeTab(t, 'd/13.go').active, 'd/12.go', 'back to the one before')
    is(S.tabNames(['a/b.go', 'c/b.go', 'mod:x@v1/z.go']), ['a/b.go', 'c/b.go', 'z.go'], 'names')
    return 'ok'
  })
  check('opd step: the whole tab, for who drives and who looks on', () => {
    const html = text(<StepTab ctx={ctxOf()} />)
    has(html, 'Column widths', 'This pass', 'Stack', 'Since the last stop', 'Width of the source')
    const viewer = text(<StepTab ctx={ctxOf({ driving: false, state: state({ driver: 'b', viewers: [{ id: 'b', name: 'Ben' }, { id: 'a', you: true }] }) })} />)
    has(viewer, 'Ben is driving.', 'Take over')
    has(pane({ driving: false }), 'aria-disabled="true"')
    has(text(<StepTab ctx={ctxOf({ target: { level: 'watch', operator: 'cnpg', why: 'It is CloudNativePG.' } })} />), 'can be watched, not stepped', 'CloudNativePG')
    has(text(<StepTab ctx={ctxOf({ target: { src: 'live:1/f', level: 'watch', operator: 'pxc', canMake: true } })} />), 'its source can be read, not stepped', 'Make debuggable')
    has(text(<SincePane ctx={ctxOf()} />), 'List', 'Pod in default', 'Nothing was written to the cluster.')
    has(text(<SincePane ctx={ctxOf({ stop: { ...stop, since: [] }, state: state({ groups: {} }) })} />), 'not recorded')
    return 'ok'
  })
}
