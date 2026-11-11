package cli

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fatih/color"
)

func TestSingleAndBatchUseSameResultRenderer(t *testing.T) {
	previous := config
	config = getDefaultConfig()
	config.NoColor = true
	config.ResultCount = 1
	t.Cleanup(func() { config = previous })

	fixtures := []struct {
		result SearchResult
		want   string
	}{
		{SearchResult{Category: "images", ImgSrc: "https://example.com/full.jpg", Resolution: "1200x800"}, "1200x800"},
		{SearchResult{Category: "science", Journal: "Fixture journal", Publisher: "Fixture publisher"}, "Fixture journal"},
		{SearchResult{Category: "map", Address: map[string]interface{}{"road": "Fixture road"}}, "Fixture road"},
		{SearchResult{Category: "files", Template: "torrent.html", Seed: 7, Leech: 2}, "7 seeders"},
		{SearchResult{Category: "videos", Author: "Fixture author", Length: float64(65)}, "01:05"},
		{SearchResult{Category: "general", Author: "Fixture author"}, "Fixture author"},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.result.Category, func(t *testing.T) {
			result := fixture.result
			result.Title, result.URL = "Fixture title", "https://example.com/page"
			result.Engine = "fixture"
			results := []SearchResult{result}
			body := renderedResults(results, true, "fixture")
			single := renderResultPage(results, 1, 0, true, "query")
			batch := renderBatchListing([]BatchEntry{{Query: "query", Engine: "fixture", Results: results}})
			if !strings.HasSuffix(single, body) || batch != "Query: query\n\n"+body {
				t.Fatalf("single and batch rendering diverged:\nsingle=%q\nbatch=%q\nbody=%q", single, batch, body)
			}
			if !strings.Contains(body, fixture.want) {
				t.Fatalf("category metadata lost: expected %q in %q", fixture.want, body)
			}
		})
	}
}

func TestFileRenderingPreservesStdoutAndPageNumbers(t *testing.T) {
	results := []SearchResult{
		{Title: "First", URL: "https://example.com/first"},
		{Title: "Second", URL: "https://example.com/second"},
	}
	stdout := os.Stdout
	path := filepath.Join(t.TempDir(), "results.txt")
	if err := printResultsToFile(results, 1, 1, false, false, "query", path); err != nil {
		t.Fatal(err)
	}
	if os.Stdout != stdout {
		t.Fatal("file rendering changed process stdout")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, " 2.") || !strings.Contains(text, "Second") || strings.Contains(text, "First") || strings.Contains(text, "\x1b[") {
		t.Fatalf("file output lost page selection or contains ANSI codes: %q", text)
	}
}

func TestRenderColorsAreLocalAndConcurrent(t *testing.T) {
	previous := color.NoColor
	color.NoColor = false
	t.Cleanup(func() { color.NoColor = previous })
	result := []SearchResult{{Title: "Fixture", URL: "https://example.com/page"}}
	var workers sync.WaitGroup
	for i := 0; i < 20; i++ {
		workers.Add(1)
		go func(noColor bool) {
			defer workers.Done()
			text := renderedResults(result, noColor, "fixture")
			if strings.Contains(text, "\x1b[") == noColor {
				t.Errorf("unexpected ANSI state for noColor=%v: %q", noColor, text)
			}
		}(i%2 == 0)
	}
	workers.Wait()
	if color.NoColor {
		t.Error("rendering disabled colors globally")
	}
}
