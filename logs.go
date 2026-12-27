package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type logOptions struct {
	last                             int
	blocked, follow, asJSON, content bool
}

func logs(args []string) error {
	opts := logOptions{}
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.IntVar(&opts.last, "last", 20, "show the last N matching decisions (0 for new events only)")
	fs.BoolVar(&opts.blocked, "blocked", false, "show only replacements and subagent retry requests")
	fs.BoolVar(&opts.follow, "follow", false, "wait for new decisions until Ctrl+C")
	fs.BoolVar(&opts.asJSON, "json", false, "print one JSON object per line")
	fs.BoolVar(&opts.content, "content", false, "reveal stored output if captured (may contain sensitive data)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || opts.last < 0 {
		return errors.New("usage: context-shield logs [--last N] [--blocked] [--follow] [--json] [--content]")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return opts.run(ctx, os.Stdout)
}

// Keep one cursor for all retained files. During rotation the same file moves
// from audit.jsonl to audit.jsonl.1, possibly with unread records at its end.
type logCursor struct {
	info   os.FileInfo
	offset int64
}

func (c *logCursor) read(path string, emit func(AuditRecord) error) error {
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	// Start at the active file. In steady state we open only this file and
	// read only appended bytes. On rotation, walk back to our previous inode.
	for i := 0; i <= auditBackups; i++ {
		name := path
		if i > 0 {
			name += "." + strconv.Itoa(i)
		}
		f, err := openAuditFile(name, os.O_RDONLY)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		files = append(files, f)
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if c.info != nil && os.SameFile(st, c.info) {
			break
		}
	}
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if c.info == nil || !os.SameFile(st, c.info) || st.Size() < c.offset {
			c.offset = 0
		}
		c.info = st
		if st.Size() == c.offset {
			continue
		}
		reader := bufio.NewReader(io.NewSectionReader(f, c.offset, st.Size()-c.offset))
		for {
			line, err := reader.ReadBytes('\n')
			// A concurrent write may be incomplete. Try it on the next poll.
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			c.offset += int64(len(line))
			var r AuditRecord
			if json.Unmarshal(line, &r) != nil || r.Decision == "" {
				continue
			}
			if err := emit(r); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o logOptions) run(ctx context.Context, w io.Writer) error {
	var cursor logCursor
	var tail []AuditRecord
	next := 0
	path := auditPath()
	initial := true
	receive := func(r AuditRecord) error {
		if o.blocked && (r.Decision != Replace || r.Action == "allow_after_retry") {
			return nil
		}
		if !o.content {
			r.Content = ""
		}
		if !initial {
			return o.print(w, r)
		}
		if o.last == 0 {
			return nil
		}
		// Grow only as records arrive, even when --last is very large.
		if len(tail) < o.last {
			tail = append(tail, r)
		} else {
			tail[next] = r
			next = (next + 1) % o.last
		}
		return nil
	}
	if err := cursor.read(path, receive); err != nil {
		return err
	}
	for i := range tail {
		if err := o.print(w, tail[(next+i)%len(tail)]); err != nil {
			return err
		}
	}
	if !o.follow {
		if !o.asJSON && len(tail) == 0 && o.last != 0 {
			fmt.Fprintln(os.Stderr, "No matching audit records yet.")
		}
		return nil
	}
	tail = nil
	initial = false
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := cursor.read(path, receive); err != nil {
				return err
			}
		}
	}
}

func (o logOptions) print(w io.Writer, r AuditRecord) error {
	if o.asJSON {
		return json.NewEncoder(w).Encode(r)
	}
	var line strings.Builder
	action := r.Action
	if action == "" {
		action = string(r.Decision)
	}
	fmt.Fprintf(&line, "%s  %s  %s %s", r.Timestamp.Local().Format(time.RFC3339), action, r.Client, r.Event)
	if r.Tool != "" {
		fmt.Fprintf(&line, "/%s", r.Tool)
	}
	fmt.Fprintf(&line, "  %dms", r.LatencyMS)
	if r.Cached {
		line.WriteString(" cached")
	}
	if r.Model != "" {
		fmt.Fprintf(&line, "  %s", r.Model)
	}
	if len(r.TriggeredRules) > 0 {
		fmt.Fprintf(&line, "  triggered=%s", strings.Join(r.TriggeredRules, ","))
	}
	if r.Reason != "" {
		fmt.Fprintf(&line, "  reason=%s", r.Reason)
	}
	if len(r.Scores) > 0 {
		keys := make([]string, 0, len(r.Scores))
		for k := range r.Scores {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(r.Thresholds) > 0 {
			fmt.Fprintf(&line, "  default_threshold=%g", r.Threshold)
		} else {
			fmt.Fprintf(&line, "  threshold=%g", r.Threshold)
		}
		for _, k := range keys {
			fmt.Fprintf(&line, "  %s=%g", k, r.Scores[k])
			if cutoff, ok := r.Thresholds[k]; ok {
				fmt.Fprintf(&line, "(threshold=%g)", cutoff)
			}
		}
	}
	if r.Content != "" {
		fmt.Fprintf(&line, "  content=%q", r.Content)
	}
	// Strip terminal control sequences, line breaks and Unicode bidi controls
	// from metadata. The optional content field has already been quoted.
	safe := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '�'
		}
		return r
	}, line.String())
	_, err := fmt.Fprintln(w, safe)
	return err
}
