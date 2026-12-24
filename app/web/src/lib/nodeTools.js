// nodeTools.js — the tools a database node can be taken to: the node menu's "Work with it" group
// on the canvas and the ⌘K rows under a node's name. Opening one picks the node in every tool
// (lib/sharedTarget.js investigate) and goes to the tool's page, which starts on it.
//
// Pure, so the palette's rows can be tested without a browser. `engines` is who the tool can
// reach; a tool is not offered for a node it would have to refuse.
import { engineOf } from './engines.js'
import { withTarget } from './route.js'

export const NODE_TOOLS = [
  { id: 'explorer', label: 'Query in Explorer', verb: 'Query', page: 'database-explorer', engines: ['mysql', 'postgres', 'mongodb', 'valkey'],
    help: 'Browse this node and run statements on it in the Database Explorer.' },
  { id: 'datagen', label: 'Generate data', verb: 'Generate data on', page: 'data-generator', engines: ['mysql', 'postgres', 'mongodb'],
    help: 'Fill a table on this node with realistic test data.' },
  { id: 'benchmark', label: 'Benchmark', verb: 'Benchmark', page: 'benchmark', engines: ['mysql', 'postgres', 'mongodb'],
    help: 'Put an OLTP or OLAP workload on this node and read its throughput and latency.' },
  { id: 'queryrun', label: 'Run concurrent sessions', verb: 'Run sessions on', page: 'queryrun', engines: ['mysql', 'postgres'],
    help: 'Run sessions against each other on this node in the Query Runner, and watch who waits for whom.' },
  { id: 'logs', label: 'Read its logs', verb: 'Read the logs of', page: 'diagnose/logs', engines: ['mysql', 'postgres', 'mongodb', 'valkey'],
    help: "This node's log on the Diagnose timeline." },
]

// toolsFor is the tools a node of this type can be taken to.
export function toolsFor(type) {
  const eng = engineOf(type)
  return eng ? NODE_TOOLS.filter((t) => t.engines.includes(eng)) : []
}

// toolAddress is the hash that opens a tool on a node ({ stackId, nodeId }).
export const toolAddress = (tool, t) => withTarget(tool.page, t)

// nodeToolRows is the palette's rows for the nodes a query found: for each of the first few
// nodes, the tools it can be taken to. { id: 'node-tool:<tool>:<stackId>/<nodeId>', … }.
export function nodeToolRows(nodes, perNode = 3, maxNodes = 2) {
  const out = []
  for (const n of (nodes || []).slice(0, maxNodes)) {
    for (const tool of toolsFor(n.type).slice(0, perNode)) {
      out.push({
        kind: 'nodetool', key: `nodetool:${tool.id}:${n.stackId}/${n.id}`, tool: tool.id, stackId: n.stackId, nodeId: n.id,
        nodeLabel: n.label, nodeType: n.type,
        label: `${tool.verb} ${n.label}`, hint: `${tool.label === 'Query in Explorer' ? 'Database Explorer' : tool.label} · ${n.stackName}`, icon: 'Arrow',
      })
    }
  }
  return out
}
