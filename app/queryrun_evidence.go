package main

// Query Runner — evidence from the server (spec 7.3, 7.4): placeholder, filled in by
// the evidence work.

// qrEvidenceSpec is a scenario's evidence settings.
type qrEvidenceSpec struct{}

// qrEvidenceState is a run's evidence collector.
type qrEvidenceState struct{}

// evidenceStart begins collecting when the run's cards start (after Setup).
func (run *qrRun) evidenceStart() {}

// evidenceEvent is told of card events: "start", "finish", "first-error".
func (run *qrRun) evidenceEvent(kind string, c *qrCard) {}

// evidenceStop ends collection when every card has finished, before the run is saved.
func (run *qrRun) evidenceStop() {}
