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
