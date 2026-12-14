// import-transcripts validates the archive's JSONL export, then imports each
// recording atomically. It never runs migrations or changes publishing state.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"btcpp-web/external/getters"
	"btcpp-web/internal/config"
	"btcpp-web/internal/db"
	"btcpp-web/internal/envconfig"
	"btcpp-web/internal/transcripts"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	file := flag.String("file", "", "JSONL archive export")
	apply := flag.Bool("apply", false, "write to configured database (default validates only)")
	replaceReviewed := flag.Bool("replace-reviewed", false, "explicitly allow replacing human-reviewed transcripts")
	envFile := flag.String("env", ".env", "environment file")
	flag.Parse()
	f, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 65536), 32<<20)
	var docs []transcripts.Document
	seen := map[string]bool{}
	for scanner.Scan() {
		var d transcripts.Document
		if err := json.Unmarshal(scanner.Bytes(), &d); err != nil {
			return err
		}
		if err := d.Validate(); err != nil {
			return fmt.Errorf("line %d: %w", len(docs)+1, err)
		}
		key := d.Key() + ":" + d.Language
		if seen[key] {
			return fmt.Errorf("duplicate transcript %s", key)
		}
		seen[key] = true
		docs = append(docs, d)
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !*apply {
		fmt.Printf("Validated %d transcripts; no database changes.\n", len(docs))
		return nil
	}
	env, err := envconfig.Load(*envFile)
	if err != nil {
		return err
	}
	pool, err := db.Open(context.Background(), env.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	app := &config.AppContext{DB: pool}
	failures := 0
	for _, doc := range docs {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := getters.ImportTranscript(ctx, app, doc, *replaceReviewed)
		cancel()
		if err != nil {
			failures++
			fmt.Fprintf(os.Stderr, "%s: %v\n", doc.RecordingID, err)
		}
	}
	fmt.Printf("Imported %d; failed %d.\n", len(docs)-failures, failures)
	if failures > 0 {
		return fmt.Errorf("%d imports failed; safe to resume", failures)
	}
	return nil
}
