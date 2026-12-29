package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// rag <query...> [--scope public|internal|private] [--corpus casu|wiki|both] [--limit n]
// embedding search via casu rag search --json; structured objects
// score/id/title/snippet/kind/corpus/visibility for pipelines.
func (sh *shell) ragBuiltin(args []string) (value, int) {
	scope, corpus, limit := "", "", "5"
	var query []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--scope", "--corpus", "--limit":
			if i+1 >= len(args) {
				fmt.Fprintf(sh.stderr, "rag: %s needs a value\n", args[i])
				return value{nil, "", "text"}, 2
			}
			i++
			switch args[i-1] {
			case "--scope":
				scope = args[i]
			case "--corpus":
				corpus = args[i]
			case "--limit":
				limit = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--scope=") {
				scope = strings.TrimPrefix(args[i], "--scope=")
			} else if strings.HasPrefix(args[i], "--corpus=") {
				corpus = strings.TrimPrefix(args[i], "--corpus=")
			} else if strings.HasPrefix(args[i], "--limit=") {
				limit = strings.TrimPrefix(args[i], "--limit=")
			} else {
				query = append(query, args[i])
			}
		}
	}
	if len(query) == 0 {
		fmt.Fprintln(sh.stderr, "usage: rag <query...> [--scope public|internal|private] [--corpus casu|wiki|both] [--limit n]")
		return value{nil, "", "text"}, 2
	}
	if _, err := strconv.Atoi(limit); err != nil {
		fmt.Fprintln(sh.stderr, "rag: --limit must be a number")
		return value{nil, "", "text"}, 2
	}
	argv := []string{"rag", "search", strings.Join(query, " "), "--limit", limit, "--json"}
	if scope != "" {
		argv = append(argv, "--scope", scope)
	}
	if corpus != "" {
		argv = append(argv, "--corpus", corpus)
	}
	out, err := runCasu(argv)
	if err != nil {
		fmt.Fprintln(sh.stderr, "rag:", err)
		return value{nil, "", "text"}, 1
	}
	objs, text, err := parseRag(out)
	if err != nil {
		fmt.Fprintln(sh.stderr, "rag:", err)
		return value{nil, "", "text"}, 1
	}
	return value{objs, text, "rag-result"}, 0
}

func runCasu(argv []string) ([]byte, error) {
	if bin := os.Getenv("CASU_BIN"); bin != "" {
		return exec.Command(bin, argv...).Output()
	}
	home, _ := os.UserHomeDir()
	shim := filepath.Join(home, ".local", "bin", "casu")
	if _, err := os.Stat(shim); err == nil {
		return exec.Command(shim, argv...).Output()
	}
	src := filepath.Join(home, "workspace", "casu", "src", "casu.js")
	return exec.Command("node", append([]string{src}, argv...)...).Output()
}

func parseRag(out []byte) ([]map[string]any, string, error) {
	var doc struct {
		Results []struct {
			ID         string  `json:"id"`
			Title      string  `json:"title"`
			Summary    string  `json:"summary"`
			Kind       string  `json:"kind"`
			Corpus     string  `json:"corpus"`
			Visibility string  `json:"visibility"`
			Score      float64 `json:"score"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, "", fmt.Errorf("casu rag output not json: %w", err)
	}
	objs := make([]map[string]any, 0, len(doc.Results))
	var b strings.Builder
	for _, r := range doc.Results {
		objs = append(objs, map[string]any{
			"score": r.Score, "id": r.ID, "title": r.Title, "snippet": r.Summary,
			"kind": r.Kind, "corpus": r.Corpus, "visibility": r.Visibility,
		})
		fmt.Fprintf(&b, "%.4f\t%s\t%s\n", r.Score, r.ID, r.Title)
	}
	return objs, b.String(), nil
}
