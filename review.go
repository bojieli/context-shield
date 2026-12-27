package main

import (
	"os"
	"time"
)

// Audit in the short-lived hook. A shared worker never needs to know whether
// a specific invocation has opted into recording its result.
func auditor(client string, e Event) func([]byte) Verdict {
	return func(b []byte) Verdict {
		start := time.Now()
		d := checkLocal(client, b)
		recordDecision(client, e, d, b, time.Since(start))
		return d.Verdict
	}
}

func recordDecision(client string, e Event, d Decision, b []byte, elapsed time.Duration) {
	if os.Getenv("CONTEXT_SHIELD_AUDIT") == "off" {
		return
	}
	r := AuditRecord{Timestamp: time.Now().UTC(), Client: client, Event: e.Event, Tool: e.Name,
		SessionID: e.SessionID, ToolUseID: e.ToolUseID, Decision: d.Verdict, TriggeredRules: d.Triggered,
		Scores: d.Scores, Threshold: d.Threshold, Thresholds: d.Thresholds, Model: d.Model, LatencyMS: elapsed.Milliseconds(), Cached: d.Cached, Reason: d.Reason}
	switch d.Verdict {
	case Pass:
		r.Action = "allow"
	case Unavailable:
		r.Action = "fail_open"
	case Replace:
		r.Action = "replace"
		if e.Event == "SubagentStop" {
			if e.Active {
				r.Action = "allow_after_retry"
			} else {
				r.Action = "retry"
			}
		}
		if os.Getenv("CONTEXT_SHIELD_LOG_CONTENT") == "1" && r.Action != "allow_after_retry" {
			r.Content = string(b)
		}
	}
	// Reporting failure must never alter a host decision or pollute hook stdout.
	_ = writeAudit(r)
}
