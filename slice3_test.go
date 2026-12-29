package main

import (
	"bytes"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestHeredocExpandQuotedTabStrip(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	sh.vars = map[string]string{"WHO": "oz"}
	code := sh.runLine("cat <<EOF\nhello $WHO\nEOF")
	if code != 0 || out.String() != "hello oz\n" {
		t.Fatalf("expand code=%d out=%q", code, out)
	}
	out.Reset()
	sh.runLine("cat <<'EOF'\nliteral $WHO\nEOF")
	if out.String() != "literal $WHO\n" {
		t.Fatalf("quoted %q", out)
	}
	out.Reset()
	sh.runLine("cat <<-EOF\n\t\tindented\n\tEOF")
	if out.String() != "indented\n" {
		t.Fatalf("tab-strip %q", out)
	}
	out.Reset()
	sh.runLine("cat <<A; cat <<B\nfirst\nA\nsecond\nB")
	if out.String() != "first\nsecond\n" {
		t.Fatalf("multiple %q", out)
	}
	out.Reset()
	sh.runLine("cat <<EOF | count\none\ntwo\nthree\nEOF")
	if !strings.Contains(out.String(), "3") {
		t.Fatalf("pipeline count %q", out)
	}
	out.Reset()
	sh.runLine("while read x; do echo \"got:$x\"; done <<EOF\na\nb\nEOF")
	if out.String() != "got:a\ngot:b\n" {
		t.Fatalf("while-read heredoc %q", out)
	}
	if code := sh.runLine("cat <<EOF\nnever closed"); code != 2 {
		t.Fatalf("unterminated heredoc code=%d want 2", code)
	}
	// arithmetic shift is not a heredoc
	out.Reset()
	if code := sh.runLine("echo $((1<<3))"); code != 0 || out.String() != "8\n" {
		t.Fatalf("shift code=%d out=%q", code, out)
	}
}

func TestCaseEsac(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	sh.runLine("x=foo; case $x in f*) echo eff;; *) echo other;; esac")
	if out.String() != "eff\n" {
		t.Fatalf("%q", out)
	}
	out.Reset()
	sh.runLine("case bar in foo|baz) echo no;; b?r) echo yes;; *) echo star;; esac")
	if out.String() != "yes\n" {
		t.Fatalf("alt+glob %q", out)
	}
	out.Reset()
	code := sh.runLine("case zzz in a) echo a;; esac; echo after")
	if code != 0 || out.String() != "after\n" {
		t.Fatalf("no-match code=%d %q", code, out)
	}
	out.Reset()
	sh.runLine("case file.txt in *.txt) echo text;; *) echo other;; esac")
	if out.String() != "text\n" {
		t.Fatalf("suffix glob %q", out)
	}
	out.Reset()
	// optional leading paren, no trailing ;;
	sh.runLine("case y in (y) echo why;; (n) echo en\nesac")
	if out.String() != "why\n" {
		t.Fatalf("paren form %q", out)
	}
}

func TestTrapExitListRemove(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	sh.runLine("trap 'echo bye' EXIT; echo body")
	if out.String() != "body\n" {
		t.Fatalf("exit trap fired early %q", out)
	}
	if code := sh.finish(7); code != 7 {
		t.Fatalf("finish code=%d want 7", code)
	}
	if out.String() != "body\nbye\n" {
		t.Fatalf("exit trap %q", out)
	}
	// trap list + remove
	out.Reset()
	sh.runLine("trap 'echo hi' INT; trap")
	if !strings.Contains(out.String(), "INT") {
		t.Fatalf("trap list %q", out)
	}
	out.Reset()
	sh.runLine("trap - INT; trap")
	if strings.Contains(out.String(), "INT") {
		t.Fatalf("trap remove %q", out)
	}
	signal.Reset(syscall.SIGINT)
	// exit trap can override code via exit
	sh2, _, _ := testShell(t, "unknown", "none")
	sh2.runLine("trap 'exit 3' EXIT")
	if code := sh2.finish(0); code != 3 {
		t.Fatalf("trap exit override code=%d want 3", code)
	}
	if code := sh.runLine("trap 'echo x' BOGUS"); code != 1 {
		t.Fatalf("invalid signal code=%d want 1", code)
	}
}

func TestTrapIntSignal(t *testing.T) {
	sh, _, _ := testShell(t, "unknown", "none")
	out := &syncBuffer{}
	sh.stdout = out
	sh.runLine("trap 'echo trapped-int' INT")
	syscall.Kill(os.Getpid(), syscall.SIGINT)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "trapped-int") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sh.runLine("trap - INT")
	signal.Reset(syscall.SIGINT)
	if !strings.Contains(out.String(), "trapped-int") {
		t.Fatalf("INT trap did not fire, out=%q", out.String())
	}
}

func TestJobControlWaitJobsFgBgKill(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	// background + jobs + wait
	code := sh.runLine("sleep 0.2 & echo started; jobs; wait; echo done")
	if code != 0 {
		t.Fatalf("code=%d out=%q", code, out)
	}
	for _, want := range []string{"started", "[1] Running sleep 0.2 &", "done"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	// $! is set
	out.Reset()
	sh.runLine("sleep 0.05 & echo bgpid=$!; wait")
	if !strings.Contains(out.String(), "bgpid=") || strings.Contains(out.String(), "bgpid=\n") {
		t.Fatalf("$! %q", out)
	}
	// fg returns job exit
	out.Reset()
	code = sh.runLine("sleep 0.05 & fg %1; echo fg-exit=$?")
	if code != 0 || !strings.Contains(out.String(), "fg-exit=0") {
		t.Fatalf("fg code=%d %q", code, out)
	}
	// kill %job, wait reports signal exit
	out.Reset()
	sh.runLine("sleep 5 & kill %1; wait %1; echo wait-exit=$?")
	if !strings.Contains(out.String(), "wait-exit=143") {
		t.Fatalf("kill/wait %q", out)
	}
	// STOP -> jobs shows Stopped -> bg resumes -> wait completes
	out.Reset()
	code = sh.runLine("sleep 0.3 & kill -STOP %1; jobs; bg %1; wait; echo resumed")
	if code != 0 || !strings.Contains(out.String(), "Stopped") || !strings.Contains(out.String(), "resumed") {
		t.Fatalf("stop/bg code=%d %q", code, out)
	}
	// wait with no jobs is 0; fg with no job is 1
	if code := sh.runLine("wait"); code != 0 {
		t.Fatalf("bare wait code=%d", code)
	}
	if code := sh.runLine("fg %99"); code != 1 {
		t.Fatalf("fg missing job code=%d want 1", code)
	}
}

func TestInteractivePromptAndContinuation(t *testing.T) {
	sh, out, _ := testShell(t, "unknown", "none")
	t.Setenv("PS1", "PROMPT> ")
	t.Setenv("PS2", "CONT> ")
	var prompt bytes.Buffer
	in := strings.NewReader("echo one\nif true; then\necho two\nfi\ncat <<EOF\nheredoc-body\nEOF\nexit 5\necho never\n")
	code := sh.runInteractive(in, &prompt)
	if code != 5 {
		t.Fatalf("interactive exit code=%d want 5", code)
	}
	if out.String() != "one\ntwo\nheredoc-body\n" {
		t.Fatalf("interactive stdout polluted: %q", out)
	}
	if !strings.Contains(prompt.String(), "PROMPT> ") || !strings.Contains(prompt.String(), "CONT> ") {
		t.Fatalf("prompt missing: %q", prompt.String())
	}
	if strings.Contains(out.String(), "PROMPT") {
		t.Fatalf("prompt leaked to stdout")
	}
	// PS1 escapes
	t.Setenv("PS1", `\u@\h \w\$ `)
	p := expandPS1(os.Getenv("PS1"))
	if !strings.Contains(p, "@") || strings.HasSuffix(p, `\$ `) {
		t.Fatalf("ps1 expand %q", p)
	}
	if !needsInput("if true; then") || needsInput("echo hi") || !needsInput("echo 'open") || !needsInput("cat <<EOF\nbody") {
		t.Fatalf("needsInput wrong")
	}
}

func TestExitBuiltinAndCleanRefusal(t *testing.T) {
	sh, out, errb := testShell(t, "red", "none")
	code := sh.runLine("git push origin main")
	if code != 126 || !strings.Contains(out.String(), `"decision":"deny"`) ||
		!strings.Contains(errb.String(), "refused") {
		t.Fatalf("refusal code=%d stdout=%q stderr=%q", code, out, errb)
	}
	sh2, out2, _ := testShell(t, "unknown", "none")
	if code := sh2.runLine("echo out; exit 3; echo never"); code != 3 || out2.String() != "out\n" {
		t.Fatalf("exit code=%d out=%q", code, out2)
	}
}
