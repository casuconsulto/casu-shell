package main

// capture record (spec casu-progress capture-record, oz
// 2027-01-02): gloss tiers, fail-closed scrubbing, streaming
// output capture, bypass recording. bypass warning
// presentation is an explicitly open spec piece — not
// implemented here; entries are recorded and counted only.
import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	captureInlineBytes = 4096
	captureInlineLines = 50
	captureTailBytes   = 2048
	captureFailureCap  = 1024 * 1024
	captureExplicitCap = 10 * 1024 * 1024
	captureValueCap    = 4 * 1024 * 1024
	captureArgCap      = 256
)

// gloss taxonomy as inspectable data; promotion by history
// frequency / friction. unknown never assumed read-only.
type glossEntry struct {
	Tier, Class, Enforcement string
	Match                    []string
}

var glossTaxonomy = []glossEntry{
	{"casu", "casu", "free", []string{"casu"}},
	{"known", "git-read", "free", []string{"git:status", "git:log",
		"git:diff", "git:show", "git:branch", "git:rev-parse"}},
	{"known", "git-write", "warn-record", []string{"git:add",
		"git:commit", "git:checkout", "git:switch", "git:merge",
		"git:rebase", "git:stash", "git:reset", "git:rm", "git:mv",
		"git:init", "git:clone", "git:fetch", "git:pull", "git:tag"}},
	{"known", "git-publish", "refuse", []string{"git:push"}},
	{"known", "test", "free", []string{"node:test", "go:test",
		"npm:test", "bun:test", "pytest", "cargo:test"}},
	{"known", "build", "warn-record", []string{"go:build",
		"npm:build", "bun:build", "cargo:build", "make"}},
	{"known", "deploy", "refuse", []string{"deploy"}},
	{"known", "destructive", "refuse", []string{"rm"}},
	{"known", "file-mutation", "warn-record", []string{"cp", "mv",
		"mkdir", "touch", "chmod", "chown", "tee", "dd", "ln", "sed",
		"install"}},
	{"known", "network", "warn-record", []string{"curl", "wget",
		"ssh", "scp", "rsync"}},
	{"read", "read", "free", []string{"ls", "cat", "grep", "rg",
		"head", "tail", "wc", "pwd", "echo", "printf", "which",
		"stat", "file", "find", "du", "df", "ps", "env", "date",
		"true", "false", "test", "["}},
}

type gloss struct {
	Tier, Class, Enforcement, Gloss string
}

func classifyGloss(args []string, redirect map[string]string) gloss {
	i := 0
	for i < len(args) && regexp.MustCompile(
		`^[A-Za-z_][A-Za-z0-9_]*=`).MatchString(args[i]) {
		i++
	}
	a := args[i:]
	if len(a) == 0 {
		return gloss{"read", "read", "free", "assignment"}
	}
	base := filepath.Base(a[0])
	key := base
	switch {
	case base == "casu" || strings.HasSuffix(a[0], "casu.js") ||
		(len(a) > 1 && strings.HasSuffix(a[1], "casu.js")):
		key = "casu"
	case base == "git":
		key = "git:" + gitSubcommand(a)
	case (base == "node" || base == "go" || base == "npm" ||
		base == "bun" || base == "cargo") && len(a) > 1 &&
		!strings.HasPrefix(a[1], "-"):
		key = base + ":" + a[1]
	case strings.Contains(base, "deploy"):
		key = "deploy"
	}
	g := gloss{"unknown", "unknown", "warn-record", base}
	for _, e := range glossTaxonomy {
		for _, m := range e.Match {
			if m == key || m == base {
				g = gloss{e.Tier, e.Class, e.Enforcement, base}
			}
		}
	}
	if base == "git" {
		g.Gloss = "git " + gitSubcommand(a)
	} else if g.Class == "casu" && len(a) > 1 {
		g.Gloss = "casu " + strings.Join(a[1:min(3, len(a))], " ")
	} else if len(a) > 1 && !strings.HasPrefix(a[1], "-") {
		g.Gloss = base + " " + a[1]
	}
	if (redirect[">"] != "" || redirect[">>"] != "") &&
		g.Enforcement == "free" {
		g.Class, g.Enforcement = "write", "warn-record"
		if g.Tier == "read" {
			g.Tier = "known"
		}
	}
	return g
}

// ---- scrubbing, fail closed, typed placeholders ----
var (
	secretFlagRe = regexp.MustCompile(
		`^--?(token|password|passwd|secret|api[-_]?key|auth|credential|private[-_]?key|access[-_]?key)$`)
	secretNameRe = regexp.MustCompile(
		`(KEY|TOKEN|SECRET|PASSWORD|PASSWD|AUTH|CREDENTIAL|PRIVATE|BEARER|SESSION|COOKIE)`)
	urlUserinfoRe = regexp.MustCompile(`([a-z][a-z0-9+.-]*://)[^/@\s]+@`)
	urlQueryRe    = regexp.MustCompile(
		`(?i)([?&][^=&#\s]*(?:token|key|secret|auth|password|session)[^=&#\s]*=)([^&#\s]+)`)
	authHeaderRe = regexp.MustCompile(
		`(?i)(authorization\s*[:=]\s*)(bearer\s+)?(\S+)`)
	bearerRe    = regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]{8,})`)
	assignRe    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=([\s\S]*)$`)
	credShapeRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{32,}$`)
)

func placeholder(kind, v string) string {
	return fmt.Sprintf("<%s:len=%d>", kind, len(v))
}

func scrubArg(s string) string {
	if regexp.MustCompile(`^<(secret|userinfo):len=\d+>$`).MatchString(s) {
		return s
	}
	s = urlUserinfoRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := urlUserinfoRe.FindStringSubmatch(m)
		return parts[1] + placeholder("userinfo",
			m[len(parts[1]):len(m)-1]) + "@"
	})
	s = urlQueryRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := urlQueryRe.FindStringSubmatch(m)
		return parts[1] + placeholder("secret", parts[2])
	})
	s = authHeaderRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := authHeaderRe.FindStringSubmatch(m)
		return parts[1] + parts[2] + placeholder("secret", parts[3])
	})
	s = bearerRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := bearerRe.FindStringSubmatch(m)
		return "bearer " + placeholder("secret", parts[1])
	})
	if m := assignRe.FindStringSubmatch(s); m != nil &&
		secretNameRe.MatchString(m[1]) {
		return m[1] + "=" + placeholder("secret", m[2])
	}
	if credShapeRe.MatchString(s) &&
		strings.ContainsAny(s, "0123456789") &&
		strings.ContainsAny(s,
			"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return placeholder("secret", s)
	}
	if len(s) > captureArgCap {
		s = s[:captureArgCap] +
			fmt.Sprintf("<truncated:len=%d>", len(s))
	}
	return s
}

func scrubArgv(args []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if eq := strings.Index(a, "="); eq > 0 &&
			secretFlagRe.MatchString(strings.ToLower(a[:eq])) {
			out = append(out, a[:eq]+"="+
				placeholder("secret", a[eq+1:]))
			continue
		}
		if secretFlagRe.MatchString(strings.ToLower(a)) &&
			i+1 < len(args) {
			out = append(out, a, placeholder("secret", args[i+1]))
			i++
			continue
		}
		out = append(out, scrubArg(a))
	}
	return out
}

func scrubCommandString(cmd string) string {
	return strings.Join(scrubArgv(strings.Fields(cmd)), " ")
}

var whitespaceRe = regexp.MustCompile(`(\s+)`)

func scrubText(s string) string {
	parts := whitespaceRe.Split(s, -1)
	seps := whitespaceRe.FindAllString(s, -1)
	var b strings.Builder
	for i, part := range parts {
		if part != "" {
			b.WriteString(scrubArg(part))
		}
		if i < len(seps) {
			b.WriteString(seps[i])
		}
	}
	return b.String()
}

// ---- streaming output capture ----
type captureWriter struct {
	hash      hash.Hash
	bytes     int64
	inline    string
	tail      string
	value     []byte
	valueFull bool
	blob      []byte
	blobCap   int
	started   time.Time
}

func newCaptureWriter(retain bool) *captureWriter {
	cap_ := captureFailureCap
	if retain {
		cap_ = captureExplicitCap
	}
	return &captureWriter{hash: sha256.New(), blobCap: cap_,
		started: time.Now()}
}

func (w *captureWriter) Write(p []byte) (int, error) {
	w.hash.Write(p)
	w.bytes += int64(len(p))
	s := string(p)
	if len(w.inline) < captureInlineBytes {
		w.inline = (w.inline + s)
		if len(w.inline) > captureInlineBytes {
			w.inline = w.inline[:captureInlineBytes]
		}
	}
	w.tail += s
	if len(w.tail) > captureTailBytes {
		w.tail = w.tail[len(w.tail)-captureTailBytes:]
	}
	if len(w.value) < captureValueCap {
		take := p
		if len(w.value)+len(take) > captureValueCap {
			take = take[:captureValueCap-len(w.value)]
			w.valueFull = true
		}
		w.value = append(w.value, take...)
	} else {
		w.valueFull = true
	}
	if len(w.blob) < w.blobCap {
		take := p
		if len(w.blob)+len(take) > w.blobCap {
			take = take[:w.blobCap-len(w.blob)]
		}
		w.blob = append(w.blob, take...)
	}
	return len(p), nil
}

func (w *captureWriter) running() map[string]any {
	return map[string]any{"state": "running",
		"bytesSoFar": w.bytes,
		"elapsedMs":  time.Since(w.started).Milliseconds()}
}

func (w *captureWriter) fields(exit int, signal string) map[string]any {
	lines := strings.Split(w.inline, "\n")
	large := w.bytes > captureInlineBytes ||
		len(lines) > captureInlineLines
	out := map[string]any{
		"outputHash":  hex.EncodeToString(w.hash.Sum(nil)),
		"outputBytes": w.bytes, "exit": exit,
	}
	if signal != "" {
		out["signal"] = signal
	}
	if large {
		out["outputTail"] = scrubText(w.tail)
		out["tailExcerptOfBytes"] = w.bytes
		summary := ""
		for _, l := range strings.Split(w.tail, "\n") {
			if strings.TrimSpace(l) != "" {
				summary = l
			}
		}
		out["outputSummary"] = truncateStr(scrubText(summary), 200)
	} else {
		inline := w.inline
		if len(lines) > captureInlineLines {
			inline = strings.Join(lines[:captureInlineLines], "\n")
		}
		out["outputInline"] = scrubText(inline)
		summary := ""
		for _, l := range strings.Split(inline, "\n") {
			if strings.TrimSpace(l) != "" {
				summary = l
				break
			}
		}
		out["outputSummary"] = truncateStr(scrubText(summary), 200)
	}
	return out
}

func truncateStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// boundTxID: explicit env (delegate/tx-bound job) wins, else
// session owner lookup via casu, cached on the shell.
func (sh *shell) boundTxID() string {
	if v := os.Getenv("CASU_TX_ID"); v != "" {
		return v
	}
	if sh.captureTxID != "" {
		return sh.captureTxID
	}
	if !sh.txTouched || os.Getenv("CASU_SHELL_LIFECYCLE") == "0" ||
		os.Getenv("CASU_SHELL_STATE_FILE") != "" {
		return ""
	}
	args := append(casuCLI()[1:], "tx", "bound",
		"--session", sh.sessionID(), "--json")
	out, err := exec.Command(casuCLI()[0], args...).Output()
	if err != nil {
		return ""
	}
	var r struct {
		Tx *string `json:"tx"`
	}
	if json.Unmarshal(out, &r) == nil && r.Tx != nil {
		sh.captureTxID = *r.Tx
	}
	return sh.captureTxID
}

// forwardCapture sends the action/bypass to casu exec-post.
// sync: scripted sessions must see the record land. only
// called when bound or bypassing, never per read command.
func (sh *shell) forwardCapture(cmd *command, g gloss, exit int,
	signal string, dur time.Duration) {
	if os.Getenv("CASU_SHELL_LIFECYCLE") == "0" ||
		os.Getenv("CASU_SHELL_STATE_FILE") != "" {
		return
	}
	txID := sh.boundTxID()
	bypass := txID == "" && g.Enforcement == "warn-record"
	override := os.Getenv("CASU_CAPTURE_OVERRIDE_REASON")
	if txID == "" && !bypass && override == "" {
		return
	}
	cwd, _ := os.Getwd()
	outputText := ""
	if sh.lastCapture != nil {
		outputText = sh.lastCapture.tail
	}
	action := map[string]any{
		"extract": extractGloss(cmd.args, outputText),
		"at":      time.Now().UTC().Format(time.RFC3339),
		"source":  "cash", "tier": g.Tier, "class": g.Class,
		"gloss":   g.Gloss,
		"command": strings.Join(scrubArgv(cmd.args), " "),
		"cwd":     cwd, "durationMs": dur.Milliseconds(),
	}
	if sh.lastCapture != nil {
		for k, v := range sh.lastCapture.fields(exit, signal) {
			action[k] = v
		}
	}
	b, _ := json.Marshal(action)
	args := append(casuCLI()[1:], "lifecycle", "exec-post",
		"--cwd", cwd, "--command", action["command"].(string),
		"--exit", fmt.Sprint(exit), "--class", g.Class,
		"--duration-ms", fmt.Sprint(dur.Milliseconds()),
		"--capture", string(b), "--session", sh.sessionID(),
		"--json")
	if txID != "" {
		args = append(args, "--tx", txID)
	}
	if sh.captureDirtyDelta != nil {
		// dirty delta rides inside capture action json
		action["dirtyDelta"] = sh.captureDirtyDelta
		b, _ = json.Marshal(action)
		for i, a := range args {
			if a == "--capture" && i+1 < len(args) {
				args[i+1] = string(b)
			}
		}
	}
	if job := os.Getenv("CASU_DELEGATE_JOB"); job != "" {
		args = append(args, "--job", job)
	}
	if override != "" {
		args = append(args, "--override-reason", override)
	}
	events := fileEventsFor(cmd.args, cmd.redirect,
		action["command"].(string), exit)
	if len(events) > 0 {
		if eb, err := json.Marshal(events); err == nil {
			args = append(args, "--events", string(eb))
		}
	}
	if _, err := exec.Command(casuCLI()[0], args...).Output(); err != nil {
		// capture gap is recorded, never silent actions:0
		record(map[string]any{"kind": "capture-gap",
			"cmd": action["command"], "tx": txID,
			"session": sh.sessionID(),
			"error":   err.Error()})
	}
}

// extractGloss: per-class fields (spec extract table).
func extractGloss(args []string, output string) map[string]any {
	g := classifyGloss(args, nil)
	nonFlag := []string{}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			nonFlag = append(nonFlag, scrubArg(a))
		}
	}
	out := map[string]any{}
	switch {
	case strings.HasPrefix(g.Class, "git-"):
		out["subcommand"] = gitSubcommand(args)
		if len(nonFlag) > 1 {
			out["pathspec"] = nonFlag[1:]
		}
		if m := regexp.MustCompile(`\[[^\]]*\b([0-9a-f]{7,40})\]`).
			FindStringSubmatch(output); m != nil {
			out["commitHash"] = m[1]
		}
	case g.Class == "test" || g.Class == "build":
		out["runner"] = filepath.Base(args[0])
		out["target"] = nonFlag
		if m := regexp.MustCompile(`(?i)(\d+)\s+(?:pass|passed|passing)`).
			FindStringSubmatch(output); m != nil {
			out["passCount"] = m[1]
		}
		if m := regexp.MustCompile(`(?i)(\d+)\s+(?:fail|failed|failing)`).
			FindStringSubmatch(output); m != nil {
			out["failCount"] = m[1]
		}
	case g.Class == "deploy":
		if len(nonFlag) > 0 {
			out["property"] = nonFlag[0]
		}
		for _, a := range args {
			if a == "dev" || a == "preview" || a == "prod" {
				out["channel"] = a
			}
		}
		if m := regexp.MustCompile(`https?://[^\s"']+`).
			FindString(output); m != "" {
			out["url"] = scrubArg(m)
		}
	case g.Class == "file-mutation" || g.Class == "destructive":
		out["paths"] = nonFlag
	case g.Class == "network":
		for _, a := range args {
			if strings.Contains(a, "://") {
				rest := strings.SplitN(a, "://", 2)[1]
				out["host"] = scrubArg(strings.Split(rest, "/")[0])
			}
		}
		out["methodClass"] = "transfer"
		if filepath.Base(args[0]) == "curl" {
			out["methodClass"] = "GET"
		}
		for i, a := range args {
			if a == "-X" && i+1 < len(args) {
				out["methodClass"] = strings.ToUpper(args[i+1])
			}
		}
	case g.Class == "casu":
		out["verb"] = strings.Join(args[1:min(3, len(args))], " ")
	}
	return out
}

// dirtySnapshot: git porcelain paths in cwd repo, nil outside.
func dirtySnapshot() map[string]bool {
	out, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if len(l) > 3 {
			set[l[3:]] = true
		}
	}
	return set
}

func dirtyDelta(before, after map[string]bool) []string {
	if before == nil || after == nil {
		return nil
	}
	var delta []string
	for p := range after {
		if !before[p] {
			delta = append(delta, p)
		}
	}
	for p := range before {
		if !after[p] {
			delta = append(delta, p)
		}
	}
	return delta
}
