package main

import (
	"strings"
	"testing"
)

const captureSecret = "sk-live-1234567890abcdef1234567890abcdef"

func TestGlossTiers(t *testing.T) {
	cases := []struct {
		args  []string
		class string
	}{
		{[]string{"git", "add", "a.go"}, "git-write"},
		{[]string{"git", "commit", "-m", "x"}, "git-write"},
		{[]string{"git", "push"}, "git-publish"},
		{[]string{"git", "status"}, "git-read"},
		{[]string{"ls", "-la"}, "read"},
		{[]string{"frobnicate"}, "unknown"},
		{[]string{"rm", "x"}, "destructive"},
		{[]string{"casu", "tx", "status"}, "casu"},
	}
	for _, c := range cases {
		if g := classifyGloss(c.args, nil); g.Class != c.class {
			t.Errorf("%v class=%s want %s", c.args, g.Class, c.class)
		}
	}
	if classifyGloss([]string{"frobnicate"}, nil).Enforcement == "free" {
		t.Error("unknown must never be assumed read-only/free")
	}
	if classify(&command{args: []string{"git", "add", "a"}}) != "write" {
		t.Error("git add must not classify read")
	}
	if classify(&command{args: []string{"git", "commit", "-m", "x"}}) != "write" {
		t.Error("git commit must not classify read")
	}
}

func TestScrubArgvFixtures(t *testing.T) {
	cases := [][]string{
		{"curl", "--token", captureSecret, "https://x.test/"},
		{"curl", "https://user:" + captureSecret + "@x.test/?api_key=" + captureSecret},
		{"curl", "-H", "Authorization: Bearer " + captureSecret},
		{"API_TOKEN=" + captureSecret, "deploy"},
		{"tool", "--password=" + captureSecret},
		{"tool", captureSecret},
	}
	for _, argv := range cases {
		scrubbed := strings.Join(scrubArgv(argv), " ")
		if strings.Contains(scrubbed, captureSecret) {
			t.Errorf("secret survived scrub: %v -> %s", argv, scrubbed)
		}
		if !strings.Contains(scrubbed, "<secret:len=") &&
			!strings.Contains(scrubbed, "<userinfo:len=") {
			t.Errorf("no typed placeholder: %v -> %s", argv, scrubbed)
		}
	}
}

func TestCaptureWriterBoundedYes(t *testing.T) {
	w := newCaptureWriter(false)
	chunk := []byte(strings.Repeat("yes\n", 16384))
	for i := 0; i < 200; i++ {
		w.Write(chunk)
	}
	if w.bytes < 10*1024*1024 {
		t.Fatalf("bytes=%d", w.bytes)
	}
	if len(w.blob) > captureFailureCap {
		t.Errorf("blob buffer %d over cap", len(w.blob))
	}
	if len(w.inline) > captureInlineBytes ||
		len(w.tail) > captureTailBytes ||
		len(w.value) > captureValueCap {
		t.Error("retention buffers over caps")
	}
	f := w.fields(137, "killed")
	if f["signal"] != "killed" || f["outputBytes"] != w.bytes {
		t.Errorf("kill fields wrong: %v", f)
	}
	if _, ok := f["outputInline"]; ok {
		t.Error("large output must not inline")
	}
	r := w.running()
	if r["bytesSoFar"] != w.bytes {
		t.Error("running bytes-so-far wrong")
	}
}

func TestCaptureWriterShortInline(t *testing.T) {
	w := newCaptureWriter(false)
	w.Write([]byte("hello\n"))
	f := w.fields(0, "")
	if f["outputInline"] != "hello\n" {
		t.Errorf("inline=%v", f["outputInline"])
	}
}
