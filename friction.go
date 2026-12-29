package main

// dogfood friction log (oz 2026-12-29): notice friction while using
// casu-shell, log it in the moment with last-command context, review
// weekly. log is DOGFOOD.md in this repo; casu doctor/dashboard read
// counts from it (src/friction.js). entry format, one per heading:
//
//	## 2026-12-29T02:30:00-06:00 [open] <note>
//	- last: `git push` (class git-push, exit 126, cwd /home/hatch/workspace/casu)
//	- doctor: ok · tx: none
//
// status flips [open] -> [fixed <date>] / [wontfix <date>] at review;
// entries are never deleted, the log is the dogfood record.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func dogfoodPath() string {
	if p := os.Getenv("CASU_SHELL_DOGFOOD"); p != "" {
		return p
	}
	return filepath.Join(effectiveHome(), "workspace/casu-shell/DOGFOOD.md")
}

var frictionHead = regexp.MustCompile(`^## (\S+) \[(\w+)(?: [^\]]*)?\] (.*)$`)

type frictionEntry struct {
	TS     string `json:"ts"`
	Status string `json:"status"`
	Note   string `json:"note"`
	Last   string `json:"last,omitempty"`
}

func parseFriction(text string) []frictionEntry {
	var out []frictionEntry
	for _, line := range strings.Split(text, "\n") {
		if m := frictionHead.FindStringSubmatch(line); m != nil {
			out = append(out, frictionEntry{TS: m[1], Status: m[2], Note: m[3]})
			continue
		}
		if len(out) > 0 && strings.HasPrefix(line, "- last: ") {
			out[len(out)-1].Last = strings.TrimPrefix(line, "- last: ")
		}
	}
	return out
}

func readFriction() []frictionEntry {
	b, err := os.ReadFile(dogfoodPath())
	if err != nil {
		return nil
	}
	return parseFriction(string(b))
}

// friction builtin: friction <note...> | friction list [--limit n] |
// friction count | friction review (open entries, oldest first)
func (sh *shell) frictionBuiltin(args []string) (value, int) {
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list", "review":
		entries := readFriction()
		limit := 20
		for i, a := range args {
			if a == "--limit" && i+1 < len(args) {
				limit, _ = strconv.Atoi(args[i+1])
			}
		}
		var objs []map[string]any
		for _, e := range entries {
			if sub == "review" && e.Status != "open" {
				continue
			}
			objs = append(objs, map[string]any{"ts": e.TS, "status": e.Status, "note": e.Note, "last": e.Last})
		}
		if len(objs) > limit {
			objs = objs[len(objs)-limit:]
		}
		var sb strings.Builder
		for _, o := range objs {
			fmt.Fprintf(&sb, "%s [%s] %s\n", o["ts"], o["status"], o["note"])
		}
		if sb.Len() == 0 {
			sb.WriteString("no friction entries\n")
		}
		return value{objs, sb.String(), "friction"}, 0
	case "count":
		entries := readFriction()
		open := 0
		for _, e := range entries {
			if e.Status == "open" {
				open++
			}
		}
		return value{[]map[string]any{{"total": len(entries), "open": open}},
			fmt.Sprintf("%d friction entries, %d open\n", len(entries), open), "friction"}, 0
	case "", "help", "--help":
		return value{nil, "usage: friction <note...> | friction list [--limit n] | friction count | friction review\n", "text"}, 0
	}
	note := strings.Join(args, " ")
	ts := time.Now().Format(time.RFC3339)
	cwd, _ := os.Getwd()
	last := sh.lastCmd
	if last == "" {
		last = "(none this session)"
	}
	entry := fmt.Sprintf("\n## %s [open] %s\n- last: `%s` (class %s, exit %d, cwd %s)\n- doctor: %s · tx: %s\n",
		ts, note, last, orNone(sh.lastClass), sh.lastCmdExit, cwd, orNone(sh.doctor), orNone(sh.tx))
	path := dogfoodPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintln(sh.stderr, "friction:", err)
		return value{nil, "", "text"}, 1
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(sh.stderr, "friction:", err)
		return value{nil, "", "text"}, 1
	}
	defer f.Close()
	if _, err := f.WriteString(entry); err != nil {
		fmt.Fprintln(sh.stderr, "friction:", err)
		return value{nil, "", "text"}, 1
	}
	return value{[]map[string]any{{"ts": ts, "status": "open", "note": note, "last": last}},
		fmt.Sprintf("logged friction: %s\n", note), "friction"}, 0
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
