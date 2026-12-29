package main

import (
	"bytes"
	"testing"
)

func TestParseRag(t *testing.T) {
	objs, text, err := parseRag([]byte(`{"results":[{"id":"casu:kb/x","title":"x","summary":"s","kind":"kb-topic","corpus":"casu","visibility":"public","score":1.5}]}`))
	if err != nil || len(objs) != 1 || objs[0]["id"] != "casu:kb/x" || objs[0]["snippet"] != "s" {
		t.Fatalf("objs=%v err=%v", objs, err)
	}
	if text != "1.5000\tcasu:kb/x\tx\n" {
		t.Fatalf("text=%q", text)
	}
	v := value{objs, text, "rag-result"}
	if v.render() != text {
		t.Fatal("render should keep tabular text")
	}
}

func TestRagUsage(t *testing.T) {
	var errb bytes.Buffer
	sh := &shell{stderr: &errb}
	if _, code := sh.ragBuiltin(nil); code != 2 {
		t.Fatalf("code=%d", code)
	}
}
