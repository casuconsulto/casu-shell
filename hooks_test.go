package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestHooksSilentDefaultVerboseAnnounces(t *testing.T) {
	os.Setenv("CASU_SHELL_LOG", t.TempDir()+"/log.jsonl")
	defer os.Unsetenv("CASU_SHELL_LOG")
	var errBuf bytes.Buffer
	sh := &shell{stderr: &errBuf, doctor: "ok", tx: "open"}
	os.Unsetenv("CASU_SHELL_VERBOSE")
	sh.fireHook("exec.pre", "read", "ls", 0)
	if errBuf.Len() != 0 {
		t.Fatalf("silent default violated: %q", errBuf.String())
	}
	os.Setenv("CASU_SHELL_VERBOSE", "1")
	defer os.Unsetenv("CASU_SHELL_VERBOSE")
	sh.fireHook("exec.post", "read", "ls", 0)
	if !strings.Contains(errBuf.String(), "hook exec.post") {
		t.Fatalf("verbose missing: %q", errBuf.String())
	}
}

func TestFileEventsFor(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/a.md", []byte("hi"), 0o644)
	orig, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(orig)
	evs := fileEventsFor([]string{"touch", "a.md"}, nil, "touch a.md", 0)
	if len(evs) != 1 || evs[0]["kind"] != "file.modified" {
		t.Fatalf("touch events: %v", evs)
	}
	handle := evs[0]["file"].(map[string]any)
	if handle["exists"] != true || handle["sha256"] == nil {
		t.Fatalf("handle: %v", handle)
	}
	evs = fileEventsFor([]string{"rm", "a.md"}, map[string]string{">": "out.txt"}, "rm a.md", 0)
	if len(evs) != 2 || evs[0]["kind"] != "file.deleted" || evs[1]["kind"] != "file.created" {
		t.Fatalf("rm/redirect events: %v", evs)
	}
	if fileEventsFor([]string{"touch", "a.md"}, nil, "touch a.md", 1) != nil {
		t.Fatal("failed command must produce no events")
	}
}
