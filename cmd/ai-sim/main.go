// Command ai-sim plays the role of the AI service for VSF: it scores URL strings (never downloads the pages) and
// posts the verdicts to POST /v1/ai/verdicts, so the whole AI path can be exercised without the real AI team's service.
//
//	ai-sim [run] -in urls.txt -url http://127.0.0.1:8080 -key vsf_... [-mode M] [-model ID] [-ai-url URL] [-batch 100] [-rps 100] [-out results.jsonl]
//	ai-sim setup  -node URL [-email .. -pass ..]        log in as admin, create a key with scopes check+ai_write, print it
//	ai-sim verify -check-node URL -key K -in urls.txt -results results.jsonl [-admin-node URL]
//	ai-sim kafka  -brokers localhost:9092 [-mode M] [-in urls.txt] [-for 30s]  AI over Kafka (AI_TRANSPORT=kafka), see kafka.go
//
// Modes: heuristic (default, offline, transparent rules), claude (ANTHROPIC_API_KEY), or any vendor speaking the OpenAI
// chat completions format: gemini (GEMINI_API_KEY), openai (OPENAI_API_KEY), ollama (local, no key), compat (-ai-url,
// optional AI_API_KEY). An AI mode falls back to the heuristic per URL on any error. Input: one URL per line from -in
// (or stdin); blank lines and lines starting with '#' are skipped.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
)

type config struct {
	mode, in, baseURL, key, out, model, runID string
	batch                                     int
	rps                                       float64
	dryRun                                    bool
	claudeKey                                 string
	claudeURL                                 string
	aiKey                                     string // key of an OpenAI-compatible vendor (compat.go)
	aiURL                                     string
}

// Record is one JSONL line of the -out file.
type Record struct {
	URL        string  `json:"url"`
	Verdict    string  `json:"verdict"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
	Model      string  `json:"model"`
	Source     string  `json:"source"` // heuristic | claude | gemini | openai | ollama | compat | fallback
	ExternalID string  `json:"external_id"`
	Status     string  `json:"status,omitempty"`
	ServerNote string  `json:"server_reason,omitempty"`
	EntryID    int64   `json:"entry_id,omitempty"`
	MatchType  string  `json:"match_type,omitempty"`
	Value      string  `json:"value,omitempty"`
}

const heuristicModel = "ai-sim-heuristic-v1"

func main() {
	args := os.Args[1:]
	sub := "run"

	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error

	switch sub {
	case "run":
		err = cmdRun(ctx, args)
	case "setup":
		err = cmdSetup(args)
	case "verify":
		err = cmdVerify(ctx, args)
	case "kafka":
		err = cmdKafka(ctx, args)
	default:
		err = fmt.Errorf("unknown command %q (run|setup|verify|kafka)", sub)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "ai-sim:", err)
		os.Exit(1)
	}
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	c := config{}
	fs.StringVar(&c.mode, "mode", "heuristic", modeList)
	fs.StringVar(&c.in, "in", "", "file with one URL per line (default: stdin)")
	fs.StringVar(&c.baseURL, "url", "http://127.0.0.1:8080", "VSF server base URL")
	fs.StringVar(&c.key, "key", os.Getenv("VSF_API_KEY"), "VSF API key with scope ai_write (default: $VSF_API_KEY)")
	fs.StringVar(&c.out, "out", "", "write results as JSONL to this file")
	fs.StringVar(&c.model, "model", "", "model id (default: "+defaultClaudeModel+" for claude, "+providers["gemini"].defaultModel+
		" for gemini; required for openai, ollama, compat)")
	fs.StringVar(&c.aiURL, "ai-url", "", "base URL of an OpenAI-compatible API, without /chat/completions (ollama, compat)")
	fs.StringVar(&c.runID, "run-id", "", "prefix mixed into external_id (change it to re-submit the same URLs as new results)")
	fs.IntVar(&c.batch, "batch", 100, "items per request")
	fs.Float64Var(&c.rps, "rps", 100, "max items per second (0 = unlimited)")
	fs.BoolVar(&c.dryRun, "dry-run", false, "analyze only: do not call the server")
	fs.StringVar(&c.claudeURL, "claude-url", "", "override the Claude API base URL (tests)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	c.claudeKey = os.Getenv("ANTHROPIC_API_KEY")

	if env := providers[c.mode].keyEnv; env != "" {
		c.aiKey = os.Getenv(env)
	}

	var in io.Reader = os.Stdin

	if c.in != "" {
		f, err := os.Open(c.in) // #nosec G304 -- input path is a flag of an operator-run tool
		if err != nil {
			return err
		}
		defer f.Close()

		in = f
	} else if fs.NArg() > 0 {
		f, err := os.Open(fs.Arg(0)) // #nosec G304 -- input path is an argument of an operator-run tool
		if err != nil {
			return err
		}
		defer f.Close()

		in = f
	}

	var out io.Writer
	if c.out != "" {
		f, err := os.Create(c.out) // #nosec G304 -- output path is a flag of an operator-run tool
		if err != nil {
			return err
		}
		defer f.Close()

		out = f
	}

	sum, err := run(ctx, c, in, out, os.Stderr)
	printSummary(os.Stdout, sum)

	return err
}

// Summary is the run result printed at the end.
type Summary struct {
	Total    int
	Statuses map[string]int // created/updated/skipped/invalid/error from the server
	Verdicts map[string]int // verdicts produced by the analyzer
	Sources  map[string]int
}

func printSummary(w io.Writer, s Summary) {
	if s.Statuses == nil {
		return
	}

	fmt.Fprintf(w, "total=%d created=%d updated=%d skipped=%d invalid=%d error=%d retry=%d\n", s.Total,
		s.Statuses["created"], s.Statuses["updated"], s.Statuses["skipped"], s.Statuses["invalid"], s.Statuses["error"],
		s.Statuses["retry"])
	fmt.Fprintf(w, "verdicts: %s\n", kv(s.Verdicts))
	fmt.Fprintf(w, "sources: %s\n", kv(s.Sources))
}

func kv(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}

	return strings.Join(parts, " ")
}

// byteOrderMark is U+FEFF, written by number so no invisible character ends up in the source.
const byteOrderMark = string(rune(0xFEFF))

// readURLs reads one URL per line, skipping blanks and '#' comments.
func readURLs(r io.Reader) ([]string, error) {
	var urls []string

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)

	for sc.Scan() {
		// Windows PowerShell pipes and "UTF-8 with BOM" files prefix a U+FEFF, which is not white space to TrimSpace
		// and would make the first URL invalid.
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(sc.Text()), byteOrderMark))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		urls = append(urls, line)
	}

	return urls, sc.Err()
}

func externalID(runID, model, u string) string {
	h := sha256.Sum256([]byte(runID + "|" + model + "|" + u))

	return "sim-" + hex.EncodeToString(h[:])[:24]
}

// run is the testable core: classify -> batch -> send -> JSONL + summary.
func run(ctx context.Context, c config, in io.Reader, out io.Writer, logw io.Writer) (Summary, error) {
	sum := Summary{Statuses: map[string]int{}, Verdicts: map[string]int{}, Sources: map[string]int{}}

	cl, err := newClassifier(c, logw) // validates the AI settings before any input is read
	if err != nil {
		return sum, err
	}

	if c.batch < 1 {
		c.batch = 100
	}

	if !c.dryRun && c.key == "" {
		return sum, fmt.Errorf("missing -key (or $VSF_API_KEY)")
	}

	urls, err := readURLs(in)
	if err != nil {
		return sum, err
	}

	if len(urls) == 0 {
		return sum, fmt.Errorf("no URLs in input")
	}

	an, err := NewAnalyzer()
	if err != nil {
		return sum, err
	}

	recs := classifyAll(ctx, an, cl, c, urls, logw)
	for _, r := range recs {
		sum.Verdicts[r.Verdict]++
		sum.Sources[r.Source]++
	}

	sum.Total = len(recs)

	if !c.dryRun {
		cli := &Client{BaseURL: c.baseURL, Key: c.key, RPS: c.rps}
		for i := 0; i < len(recs); i += c.batch {
			end := min(i+c.batch, len(recs))
			part := recs[i:end]

			items := make([]Item, len(part))
			for k, r := range part {
				items[k] = Item{URL: r.URL, Verdict: r.Verdict, Confidence: r.Confidence, Reason: r.Reason, Model: r.Model, ExternalID: r.ExternalID}
			}

			resp, err := cli.Send(ctx, items)
			if err != nil {
				writeRecords(out, recs)

				return sum, fmt.Errorf("batch %d-%d: %w", i, end-1, err)
			}

			if len(resp.Results) != len(part) {
				writeRecords(out, recs)

				return sum, fmt.Errorf("batch %d-%d: server returned %d results for %d items", i, end-1, len(resp.Results), len(part))
			}

			for _, res := range resp.Results {
				if res.Index < 0 || res.Index >= len(part) {
					continue
				}

				r := &part[res.Index]
				r.Status, r.ServerNote, r.EntryID, r.MatchType, r.Value = res.Status, res.Reason, res.EntryID, res.MatchType, res.Value
				sum.Statuses[res.Status]++
			}

			fmt.Fprintf(logw, "batch %d-%d sent: %v\n", i, end-1, resp.Summary)
		}
	}

	writeRecords(out, recs)

	if n := sum.Statuses["error"] + sum.Statuses["retry"]; n > 0 {
		return sum, fmt.Errorf("%d items came back with status=error/retry (safe to re-run: the endpoint is idempotent)", n)
	}

	return sum, nil
}

func writeRecords(w io.Writer, recs []Record) {
	if w == nil {
		return
	}

	enc := json.NewEncoder(w)
	for _, r := range recs {
		_ = enc.Encode(r)
	}
}

// classifyAll returns one Record per URL, in input order. AI calls run on a small worker pool; cl == nil means
// heuristic only.
func classifyAll(ctx context.Context, an *Analyzer, cl Classifier, c config, urls []string, logw io.Writer) []Record {
	recs := make([]Record, len(urls))
	sem := make(chan struct{}, 4)

	var wg sync.WaitGroup

	var mu sync.Mutex // guards fallbacks and logw

	fallbacks := 0

	for i, u := range urls {
		wg.Add(1)

		sem <- struct{}{}

		go func() {
			defer wg.Done()
			defer func() { <-sem }()

			rec := Record{URL: u, Source: "heuristic", Model: heuristicModel}
			d := an.Analyze(u)

			if cl != nil {
				if cd, err := cl.Classify(ctx, u); err == nil {
					d, rec.Source, rec.Model = cd, cl.Name(), cl.ModelName()
				} else {
					rec.Source = "fallback"

					mu.Lock()
					fallbacks++

					if fallbacks <= 3 {
						fmt.Fprintf(logw, "%s failed, using heuristic: %v\n", cl.Name(), err)
					}
					mu.Unlock()
				}
			}

			rec.Verdict, rec.Confidence, rec.Reason = d.Verdict, d.Confidence, d.Reason
			rec.ExternalID = externalID(c.runID, rec.Model, u)
			recs[i] = rec
		}()
	}

	wg.Wait()

	if fallbacks > 0 {
		fmt.Fprintf(logw, "%s fallbacks to heuristic: %d of %d\n", cl.Name(), fallbacks, len(urls))
	}

	return recs
}
