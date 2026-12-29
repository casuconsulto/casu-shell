package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testShell(t *testing.T, doctor, tx string) (*shell, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	table := `{"classes":{"read":{"state_changing":false,"doc":"kb/a.md"},"write":{"state_changing":true,"doc":"kb/a.md"},"git-push":{"state_changing":true,"doc":"kb/git.md"},"ssh":{"state_changing":true,"doc":"kb/git.md"},"deploy":{"state_changing":true,"doc":"kb/d.md"},"dns":{"state_changing":true,"doc":"kb/dns.md"},"rm":{"state_changing":true,"doc":"kb/a.md"}},"transitions":[{"class":"read","doctor":"*","tx":"*","valid":true},{"class":"write","doctor":"unknown","tx":"*","valid":true},{"class":"write","doctor":"ok","tx":"*","valid":true},{"class":"git-push","doctor":"ok","tx":"open","valid":true}],"default_valid":false}`
	p := filepath.Join(dir, "transitions.json")
	os.WriteFile(p, []byte(table), 0o644)
	t.Setenv("CASU_SHELL_TRANSITIONS", p)
	t.Setenv("CASU_SHELL_LOG", filepath.Join(dir, "log.jsonl"))
	// orient receipt present by default; veto tests remove it
	marker := filepath.Join(dir, "orient-marker")
	os.WriteFile(marker, []byte("ok\n"), 0o600)
	t.Setenv("CASU_SHELL_ORIENT_MARKER", marker)
	t.Setenv("CASU_SHELL_ORIENT", "")
	tbl, err := loadTable()
	if err != nil {
		t.Fatal(err)
	}
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	return &shell{table: tbl, doctor: doctor, tx: tx, stdout: out, stderr: errb}, out, errb
}

func TestParsePipelineQuotingEnv(t *testing.T) {
	os.Setenv("CS_X", "world")
	seqs, err := parse(`echo "hello $CS_X" | count && echo 'a b' ; false || echo recovered`)
	if err != nil {
		t.Fatal(err)
	}
	if len(seqs) != 4 {
		t.Fatalf("seqs=%d", len(seqs))
	}
	if seqs[0].pipe.cmds[0].args[1] != "hello world" {
		t.Fatalf("expand: %q", seqs[0].pipe.cmds[0].args)
	}
}

func TestExecAndOr(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	if code := sh.runLine(`false || echo recovered; echo done`); code != 0 {
		t.Fatal(code)
	}
	if out.String() != "recovered\ndone\n" {
		t.Fatalf("%q", out.String())
	}
}

func TestEnrichLsCountJson(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x"), 0o644)
	sh.runLine("ls " + dir + " | count")
	if !strings.Contains(out.String(), "2") {
		t.Fatalf("count: %q", out.String())
	}
	out.Reset()
	sh.runLine("ls " + dir + " | json")
	if !strings.Contains(out.String(), `"name":"a.txt"`) {
		t.Fatalf("json: %q", out.String())
	}
}

func TestEnrichJSONStdout(t *testing.T) {
	v := enrich(&command{args: []string{"curl"}}, `[{"a":1},{"a":2}]`)
	if v.kind != "json" || len(v.objects) != 2 {
		t.Fatalf("%+v", v)
	}
	v = enrich(&command{args: []string{"git", "status", "--porcelain"}}, " M main.go\n?? new.txt\n")
	if v.kind != "git-status" || v.objects[0]["path"] != "main.go" {
		t.Fatalf("%+v", v)
	}
}

func TestRefusalRedDoctorStateChanging(t *testing.T) {
	sh, out, errb := testShell(t, "red", "none")
	code := sh.runLine("git push origin main")
	if code != 126 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(errb.String(), "doctor red") {
		t.Fatalf("stderr=%q", errb.String())
	}
	// reason envelope on stdout: what agent harnesses surface
	for _, want := range []string{`"decision":"deny"`, `"binding":"global.doctor-ok"`,
		`"reason":"doctor red`, `"remedy":"run casu errors list`, `"exit":126`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stdout envelope missing %q: %q", want, out.String())
		}
	}
}

func TestRedirectAndRecording(t *testing.T) {
	sh, _, _ := testShell(t, "unknown", "none")
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")
	if code := sh.runLine("echo hi > " + target); code != 0 {
		t.Fatal(code)
	}
	b, _ := os.ReadFile(target)
	if string(b) != "hi\n" {
		t.Fatalf("%q", b)
	}
	log, _ := os.ReadFile(os.Getenv("CASU_SHELL_LOG"))
	if !strings.Contains(string(log), `"class":"write"`) {
		t.Fatalf("log=%s", log)
	}
}

func TestGitStatusPlainNotGarbled(t *testing.T) {
	human := "On branch main\nChanges not staged for commit:\n\tmodified:   main.go\n"
	v := enrich(&command{args: []string{"git", "status"}}, human)
	if v.kind != "text" || v.render() != human {
		t.Fatalf("plain git status must stay verbatim text: kind=%s render=%q", v.kind, v.render())
	}
	porc := " M main.go\n?? new.txt\n"
	v = enrich(&command{args: []string{"git", "-C", "repo", "status", "--porcelain"}}, porc)
	if v.kind != "git-status" || len(v.objects) != 2 || v.objects[0]["path"] != "main.go" {
		t.Fatalf("porcelain enrich: %+v", v)
	}
	if v.render() != porc {
		t.Fatalf("porcelain render must be original text, got %q", v.render())
	}
}

func TestSetXTrace(t *testing.T) {
	sh, out, errb := testShell(t, "unknown", "none")
	sh.runLine("set -x; echo hi; set +x; echo bye")
	if !strings.Contains(errb.String(), "+ echo hi") {
		t.Fatalf("xtrace missing: stderr=%q", errb.String())
	}
	if strings.Contains(errb.String(), "+ echo bye") {
		t.Fatalf("xtrace still on after set +x: %q", errb.String())
	}
	if out.String() != "hi\nbye\n" {
		t.Fatalf("stdout polluted: %q", out.String())
	}
	errb.Reset()
	sh.runLine("set -o xtrace; echo yo; set +o xtrace")
	if !strings.Contains(errb.String(), "+ echo yo") {
		t.Fatalf("set -o xtrace: %q", errb.String())
	}
}

func TestRmConventionsType(t *testing.T) {
	if classConventions["rm"] != "destructive" {
		t.Fatalf("rm conventions type = %q, want destructive (not direction)", classConventions["rm"])
	}
}
