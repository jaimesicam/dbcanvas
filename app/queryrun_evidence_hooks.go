package main

// Query Runner — what the evidence work asks of the faults work (queryrun_faults.go).

import (
	"fmt"
	"strings"
)

// faultsTake takes stacks or a live core of a server of the run (by its key, or a card's id)
// for a snapshot, and returns what to show: the folded stacks, or where the core went. A
// fatal core ("abort") is refused here: it needs the server's name typed for the run, and
// goes through POST /api/queryrun/runs/{id}/take or faultsAbort.
func (run *qrRun) faultsTake(serverKey, kind string) (string, error) {
	res, err := run.take(serverKey, qrTakeRequest{Kind: kind})
	if err != nil {
		return "", err
	}
	switch kind {
	case "stacks":
		var b strings.Builder
		fmt.Fprintf(&b, "%d sample(s), %d distinct stack(s)\n", res.Samples, len(res.Stacks))
		for _, s := range res.Stacks {
			fmt.Fprintf(&b, "%5d  %s\n", s.Count, strings.Join(s.Frames, " ← "))
		}
		return b.String(), nil
	default:
		return res.Message, nil
	}
}
