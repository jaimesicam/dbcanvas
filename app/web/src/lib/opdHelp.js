// opdHelp.js: the "?" texts of the Operator debugger's head.
export const OPD_HELP = {
  levels: 'Watch touches nothing: it reads the operator’s metrics, its log and the API server. Trace adds markers that pause the operator for a moment each, usually a few milliseconds, read values and let it run on. Step stops it where you say; while it is stopped the cluster is not managed. Start with Watch: most questions need no more.',
  log: 'The session log is what was done here and by whom: attaching, markers, stops, edits, revealed secrets. The operator log is what the operator itself writes, the lines a customer sends.',
  idle: 'An operator left stopped manages nothing and says nothing. When no command comes for this long it runs on by itself.',
  calls: 'Evaluating an expression that calls a function runs the operator’s own code, inside the operator. It can change things or hang. Off unless you need it.',
  panic: 'Stops when the operator’s code panics (crashes on a programming error), with the stack that did it, before the program goes on or ends.',
  onError: 'Puts a stop on each place where the controller’s Reconcile returns an error, and stops only when there is one.',
  snapshot: 'When one pass runs longer than this, a snapshot is taken by itself: one pause of under half a second that reads what every part of the operator waits for.',
  budget: 'The share of the time trace markers may hold the operator. Over it they are removed and you are told, so a marker on a busy line cannot slow the operator unnoticed.',
  skip: 'Functions Step into runs through without stopping: logging, error wrapping and the like. One pattern a line; * stands for anything.',
  detach: 'Leaves the debugger. The operator runs on; your markers are kept and armed again when you attach.',
  take: 'A snapshot pauses the operator once, for under half a second, and reads what every goroutine (a line of work inside the operator) is doing. For “it is not doing anything”.',
}
