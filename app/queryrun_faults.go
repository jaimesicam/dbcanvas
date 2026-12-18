package main

// Query Runner — stacks, cores and faults on the node (spec 7.5, B5): placeholder,
// filled in by the faults work.

// qrFault is one fault a scenario applies to a node.
type qrFault struct{}

// qrFaultState is a run's applied faults and their watchdogs.
type qrFaultState struct{}

// faultsStart arms the scenario's faults when the run's cards start.
func (run *qrRun) faultsStart() {}

// faultsStop undoes every fault still applied, at the run's end or Stop.
func (run *qrRun) faultsStop() {}
