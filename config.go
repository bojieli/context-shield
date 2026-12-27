package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Codex also uses the running status as the title in its /hooks browser.
var hookTitles = map[string]string{
	"PostToolUse":  "Context Shield · Checking tool output",
	"SubagentStop": "Context Shield · Reviewing subagent reply",
	"PreToolUse":   "Context Shield · Checking subagent handoff",
}

func configPath(client string) string {
	env, file := "CODEX_HOME", "hooks.json"
	if client == "claude" {
		env, file = "CLAUDE_CONFIG_DIR", "settings.json"
	}
	dir := os.Getenv(env)
	if dir == "" {
		dir = filepath.Join(home(), "."+client)
	}
	return filepath.Join(dir, file)
}
func configure(client string, install bool) error {
	path := configPath(client)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := "'" + strings.ReplaceAll(exe, "'", "'\\''") + "' hook " + client + " # context-shield:v1"
	match := map[string]string{"PostToolUse": "", "SubagentStop": ""}
	if client == "claude" {
		match["PostToolUse"] = "^(Bash|Read|Grep|Glob|Agent|Task|mcp__.*)$"
		match["PreToolUse"] = "^SubagentHandback$"
	}
	root := Obj{}
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return errors.New("refusing non-regular configuration")
	}
	data, err := os.ReadFile(path)
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		if !json.Valid(data) || d.Decode(&root) != nil || root == nil {
			return errors.New("expected strict JSON object, no changes made")
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if !install {
		return nil
	}
	hooks, ok := root["hooks"].(Obj)
	if !ok {
		if _, exists := root["hooks"]; exists {
			return errors.New("unexpected hooks format")
		}
		hooks = Obj{}
	}
	changed := false
	for event, pattern := range match {
		list, ok := hooks[event].([]any)
		if !ok && hooks[event] != nil {
			return errors.New("unexpected hook list")
		}
		var kept []any
		for _, item := range list {
			group, _ := item.(Obj)
			hs, _ := group["hooks"].([]any)
			if len(hs) == 1 {
				h, _ := hs[0].(Obj)
				c, _ := h["command"].(string)
				// Replace the previous project’s entries in place on upgrade.
				suffix := " hook " + client + " # "
				if strings.HasSuffix(c, suffix+"context-shield:v1") || strings.HasSuffix(c, suffix+"context-sieve:v1") {
					changed = true
					continue
				}
			}
			kept = append(kept, item)
		}
		if install {
			h := Obj{"type": "command", "command": cmd, "timeout": 10, "statusMessage": hookTitles[event]}
			group := Obj{"hooks": []any{h}}
			if pattern != "" {
				group["matcher"] = pattern
			}
			kept = append(kept, group)
			changed = true
		}
		if len(kept) > 0 {
			hooks[event] = kept
		} else if len(list) > 0 {
			delete(hooks, event)
		}
	}
	if !changed {
		return nil
	}
	if len(hooks) > 0 {
		root["hooks"] = hooks
	} else {
		delete(root, "hooks")
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if bytes.Equal(out, data) {
		return nil
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if data != nil {
		backup, err := os.CreateTemp(dir, ".context-shield-backup-*")
		if err != nil {
			return err
		}
		_, err = backup.Write(data)
		closeErr := backup.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		fmt.Println("Backup", backup.Name())
	}
	tmp, err := os.CreateTemp(dir, ".context-shield-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(out)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Println("Updating", path)
	return os.Rename(tmp.Name(), path)
}
