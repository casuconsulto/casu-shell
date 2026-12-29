package main

import (
	"strings"
	"testing"
)

const lsLaSample = "total 156\n" +
	"drwxrws--- 1 root root  442 Dec 29 09:34 .\n" +
	"-rw-r--r-- 2 oz   oz   1234 Dec 28  2025 notes file.txt\n" +
	"lrwxrwxrwx 1 oz   oz     11 Dec 29 03:35 link -> notes file.txt\n"

func TestLsLongEnrichOneObjectPerEntry(t *testing.T) {
	v := enrich(&command{args: []string{"ls", "-la"}}, lsLaSample)
	if v.kind != "ls-entry" || len(v.objects) != 3 {
		t.Fatalf("kind=%s objects=%d, want ls-entry/3 (total line excluded)", v.kind, len(v.objects))
	}
	o := v.objects[1]
	if o["mode"] != "-rw-r--r--" || o["links"] != 2 || o["owner"] != "oz" ||
		o["group"] != "oz" || o["size"] != 1234 || o["modified"] != "Dec 28 2025" ||
		o["name"] != "notes file.txt" {
		t.Fatalf("entry fields wrong: %v", o)
	}
	if v.objects[2]["name"] != "link" || v.objects[2]["target"] != "notes file.txt" {
		t.Fatalf("symlink split wrong: %v", v.objects[2])
	}
}

func TestLsLongRenderTabularOneLinePerEntry(t *testing.T) {
	v := enrich(&command{args: []string{"ls", "-la"}}, lsLaSample)
	lines := strings.Split(strings.TrimRight(v.render(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("render lines=%d want 3:\n%s", len(lines), v.render())
	}
	for _, want := range []string{"drwxrws---", "442", "Dec 29 09:34", "."} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("line 0 missing %q: %q", want, lines[0])
		}
	}
	if !strings.Contains(lines[2], "link  -> notes file.txt") {
		t.Fatalf("symlink line wrong: %q", lines[2])
	}
	// columns align: name column starts at same offset on every line
	off := strings.Index(lines[0], " .")
	if off < 0 || lines[1][off+1:off+6] != "notes" {
		t.Fatalf("name column not aligned:\n%s", v.render())
	}
}

func TestLsPlainUnchanged(t *testing.T) {
	out := "a.txt\nb.txt\n"
	v := enrich(&command{args: []string{"ls"}}, out)
	if len(v.objects) != 2 || v.objects[0]["name"] != "a.txt" || v.render() != out {
		t.Fatalf("plain ls changed: objs=%v render=%q", v.objects, v.render())
	}
	// -a without -l is still plain
	v = enrich(&command{args: []string{"ls", "-a"}}, ".\n..\na.txt\n")
	if len(v.objects) != 3 || v.render() != ".\n..\na.txt\n" {
		t.Fatalf("ls -a changed: objs=%v render=%q", v.objects, v.render())
	}
}

func TestLsLongPipelineStructured(t *testing.T) {
	dir := t.TempDir()
	sh, buf, _ := testShell(t, "unknown", "none")
	if code := sh.runLine("ls -la " + dir + " | count"); code != 0 {
		t.Fatalf("count exit %d", code)
	}
	if strings.TrimSpace(buf.String()) != "2" { // . and ..
		t.Fatalf("ls -la | count = %q, want 2 entries", buf.String())
	}
	buf.Reset()
	if code := sh.runLine("ls -la " + dir + " | json"); code != 0 {
		t.Fatalf("json exit %d", code)
	}
	if !strings.Contains(buf.String(), `"mode"`) || !strings.Contains(buf.String(), `"name":"."`) &&
		!strings.Contains(buf.String(), `"name": "."`) {
		t.Fatalf("json objects missing fields: %s", buf.String())
	}
}
