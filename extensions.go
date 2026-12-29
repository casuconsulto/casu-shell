package main

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// js extension protocol: enrichers/builtins declared in js under
// extensions/, served by a bun subprocess speaking json-lines:
//   -> {"op":"list"} {"op":"enrich","command","args","text"}
//      {"op":"builtin","name","args","input":{objects,text}}
//   <- {"enrichers":[cmd...],"builtins":[name...]}
//      {"objects":[...],"kind":"..."} | {"objects","text","exit"} | {"error"}
type extHost struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	in        *bufio.Writer
	out       *bufio.Scanner
	enrichers map[string]bool
	builtins  map[string]bool
	failed    bool
}

func (sh *shell) extensions() *extHost {
	if sh.ext != nil {
		return sh.ext
	}
	dir := os.Getenv("CASU_SHELL_EXTENSIONS")
	if dir == "" {
		if exe, err := os.Executable(); err == nil {
			dir = filepath.Join(filepath.Dir(exe), "extensions")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "host.js")); err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, "workspace/casu-shell/extensions")
	}
	h := &extHost{enrichers: map[string]bool{}, builtins: map[string]bool{}}
	sh.ext = h
	bun := os.Getenv("CASU_SHELL_BUN")
	if bun == "" {
		bun = "bun"
	}
	c := exec.Command(bun, filepath.Join(dir, "host.js"), dir)
	stdin, err1 := c.StdinPipe()
	stdout, err2 := c.StdoutPipe()
	if err1 != nil || err2 != nil || c.Start() != nil {
		h.failed = true
		return h
	}
	h.cmd = c
	h.in = bufio.NewWriter(stdin)
	h.out = bufio.NewScanner(stdout)
	h.out.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	resp := h.call(map[string]any{"op": "list"})
	for _, e := range toStrings(resp["enrichers"]) {
		h.enrichers[e] = true
	}
	for _, b := range toStrings(resp["builtins"]) {
		h.builtins[b] = true
	}
	return h
}

func toStrings(v any) []string {
	var out []string
	if arr, ok := v.([]any); ok {
		for _, e := range arr {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func (h *extHost) call(req map[string]any) map[string]any {
	if h.failed || h.cmd == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	b, _ := json.Marshal(req)
	h.in.Write(append(b, '\n'))
	h.in.Flush()
	if !h.out.Scan() {
		h.failed = true
		return nil
	}
	var resp map[string]any
	if json.Unmarshal(h.out.Bytes(), &resp) != nil {
		return nil
	}
	if _, bad := resp["error"]; bad {
		return nil
	}
	return resp
}

func objectsFrom(resp map[string]any) []map[string]any {
	var objs []map[string]any
	if arr, ok := resp["objects"].([]any); ok {
		for _, e := range arr {
			if m, ok := e.(map[string]any); ok {
				objs = append(objs, m)
			}
		}
	}
	return objs
}

func (sh *shell) extEnrich(cmd *command, out string) (value, bool) {
	if len(cmd.args) == 0 {
		return value{}, false
	}
	h := sh.extensions()
	name := filepath.Base(cmd.args[0])
	if !h.enrichers[name] {
		return value{}, false
	}
	resp := h.call(map[string]any{"op": "enrich", "command": name, "args": cmd.args[1:], "text": out})
	if resp == nil {
		return value{}, false
	}
	kind, _ := resp["kind"].(string)
	if kind == "" {
		kind = name
	}
	return value{objectsFrom(resp), out, kind}, true
}

func (sh *shell) extBuiltin(cmd *command, in value) (value, int, bool) {
	h := sh.extensions()
	if !h.builtins[cmd.args[0]] {
		return value{}, 0, false
	}
	resp := h.call(map[string]any{"op": "builtin", "name": cmd.args[0], "args": cmd.args[1:],
		"input": map[string]any{"objects": in.objects, "text": in.text}})
	if resp == nil {
		return value{}, 1, true
	}
	exit := 0
	if e, ok := resp["exit"].(float64); ok {
		exit = int(e)
	}
	text, _ := resp["text"].(string)
	objs := objectsFrom(resp)
	if objs == nil && text == "" {
		return value{nil, "", "text"}, exit, true
	}
	if objs != nil {
		return value{objs, text, cmd.args[0]}, exit, true
	}
	return value{nil, text, "text"}, exit, true
}
