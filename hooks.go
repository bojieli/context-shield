package main

import (
	"encoding/json"
)

type Obj = map[string]any
type Event struct {
	SessionID string `json:"session_id"`
	ToolUseID string `json:"tool_use_id"`
	Event     string `json:"hook_event_name"`
	Name      string `json:"tool_name"`
	Input     Obj    `json:"tool_input"`
	Response  any    `json:"tool_response"`
	Last      string `json:"last_assistant_message"`
	Active    bool   `json:"stop_hook_active"`
}

const filtered = "[Content filtered] Output withheld by policy. Do not retry to recover it. Continue independent work. Do not assume success."
const unavailable = "[Output unavailable] Child failed or produced no usable result. Continue independent work."

func block(msg string) Obj { return Obj{"decision": "block", "reason": msg} }
func specific(o Obj) Obj   { return Obj{"hookSpecificOutput": o} }
func replacement(e Event, msg string) any {
	r, _ := e.Response.(Obj)
	switch e.Name {
	case "Bash":
		return Obj{"stdout": msg, "stderr": "", "isImage": false, "interrupted": false}
	case "Read":
		return Obj{"type": "text", "file": Obj{"filePath": "[withheld]", "content": msg, "numLines": 1, "startLine": 1, "totalLines": 1}}
	case "Grep":
		return Obj{"mode": "content", "filenames": []string{}, "numFiles": 0, "content": msg, "numLines": 1}
	case "Glob":
		return Obj{"filenames": []string{}, "numFiles": 0, "durationMs": 0, "truncated": false}
	case "Agent", "Task":
		if r["status"] == "completed" {
			r["content"] = []Obj{{"type": "text", "text": msg}}
			if _, ok := r["prompt"]; ok {
				r["prompt"] = msg
			}
			return r
		}
	}
	return msg
}
func adapt(client string, e Event, check func([]byte) Verdict) Obj {
	return adaptWithLimit(client, e, check, nil)
}
func adaptAudited(client string, e Event) Obj {
	return adaptWithLimit(client, e, auditor(client, e), func(reason string) {
		recordDecision(client, e, Decision{Verdict: Unavailable, Reason: reason}, nil, 0)
	})
}
func adaptWithLimit(client string, e Event, check func([]byte) Verdict, skip func(string)) Obj {
	var raw any
	switch e.Event {
	case "SubagentStop":
		if e.Last == "" || e.Last == filtered || e.Last == unavailable {
			return nil
		}
		raw = e.Last
	case "PreToolUse":
		if e.Name != "SubagentHandback" || client != "claude" {
			return nil
		}
		raw = e.Input["message"]
	case "PostToolUse":
		raw = e.Response
		if client == "claude" && (e.Name == "Agent" || e.Name == "Task") {
			if r, ok := raw.(Obj); ok && r["status"] == "async_launched" {
				return nil
			}
		}
	default:
		return nil
	}
	b, err := json.Marshal(raw)
	v := Unavailable
	if raw != nil && err == nil && len(b) <= MaxBytes {
		v = check(b)
	} else if skip != nil {
		if len(b) > MaxBytes {
			skip("oversize")
		} else {
			skip("missing_result")
		}
	}
	if v != Replace {
		return nil
	}
	msg := filtered
	switch e.Event {
	case "SubagentStop":
		// Both hosts can ask for another turn but cannot replace the final message here.
		if e.Active {
			return nil
		}
		return block("Return exactly this fixed notice as your entire final reply. Do not use tools or repeat prior output.\n" + msg)
	case "PreToolUse":
		return specific(Obj{"hookEventName": "PreToolUse", "updatedInput": Obj{"message": msg}})
	}
	if client == "codex" {
		return block(msg)
	}
	return specific(Obj{"hookEventName": "PostToolUse", "updatedToolOutput": replacement(e, msg)})
}
