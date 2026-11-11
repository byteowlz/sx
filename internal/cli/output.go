package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func cleanSearchResult(result SearchResult) map[string]interface{} {
	cleaned := make(map[string]interface{})

	if result.Title != "" {
		cleaned["title"] = result.Title
	}
	if result.URL != "" {
		cleaned["url"] = result.URL
	}
	if result.Content != "" {
		cleaned["content"] = result.Content
	}
	if result.Engine != "" {
		cleaned["engine"] = result.Engine
	}
	if len(result.Engines) > 0 {
		cleaned["engines"] = result.Engines
	}
	if result.Category != "" {
		cleaned["category"] = result.Category
	}
	if result.Template != "" {
		cleaned["template"] = result.Template
	}
	if result.PublishedDate != "" {
		cleaned["publishedDate"] = result.PublishedDate
	}
	if result.Author != "" {
		cleaned["author"] = result.Author
	}
	if result.Length != nil {
		cleaned["length"] = result.Length
	}
	if result.Source != "" {
		cleaned["source"] = result.Source
	}
	if result.Resolution != "" {
		cleaned["resolution"] = result.Resolution
	}
	if result.ImgSrc != "" {
		cleaned["img_src"] = result.ImgSrc
	}
	if result.ThumbnailSrc != "" {
		cleaned["thumbnail_src"] = result.ThumbnailSrc
	}
	if result.Width > 0 {
		cleaned["width"] = result.Width
	}
	if result.Height > 0 {
		cleaned["height"] = result.Height
	}
	if len(result.Address) > 0 {
		cleaned["address"] = result.Address
	}
	if result.Longitude != 0 {
		cleaned["longitude"] = result.Longitude
	}
	if result.Latitude != 0 {
		cleaned["latitude"] = result.Latitude
	}
	if result.Journal != "" {
		cleaned["journal"] = result.Journal
	}
	if result.Publisher != "" {
		cleaned["publisher"] = result.Publisher
	}
	if result.MagnetLink != "" {
		cleaned["magnetlink"] = result.MagnetLink
	}
	if result.Seed != 0 {
		cleaned["seed"] = result.Seed
	}
	if result.Leech != 0 {
		cleaned["leech"] = result.Leech
	}
	if result.FileSize != "" {
		cleaned["filesize"] = result.FileSize
	}
	if result.Size != "" {
		cleaned["size"] = result.Size
	}
	if result.Metadata != "" {
		cleaned["metadata"] = result.Metadata
	}

	return cleaned
}

func searchJSONOutput(results []SearchResult, query string, clean bool) map[string]interface{} {
	var payload interface{} = results
	if clean {
		cleaned := make([]map[string]interface{}, len(results))
		for i, result := range results {
			cleaned[i] = cleanSearchResult(result)
		}
		payload = cleaned
	}
	return map[string]interface{}{"query": query, "results": payload}
}

func printJSONResults(results []SearchResult, query string) error {
	return printJSON(searchJSONOutput(results, query, false))
}

func printJSONResultsClean(results []SearchResult, query string) error {
	return printJSON(searchJSONOutput(results, query, true))
}

func printJSON(v interface{}) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Println(string(data))
	return err
}

func writeJSONFile(path string, v interface{}) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func writeTextFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func writeOutput(content, path string) error {
	if path != "" {
		return writeTextFile(path, content)
	}
	_, err := fmt.Print(content)
	return err
}

func renderLinks(results []SearchResult) string {
	var out strings.Builder
	for _, result := range results {
		if link := resultLink(result); link != "" {
			out.WriteString(link)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func printLinksOnly(results []SearchResult, outputFile string) error {
	return writeOutput(renderLinks(results), outputFile)
}

func printJSONToFile(results []SearchResult, outputFile string, query string, clean bool) error {
	return writeJSONFile(outputFile, searchJSONOutput(results, query, clean))
}

func printResultsToFile(results []SearchResult, count, startAt int, expand, noColor bool, query, outputFile string) error {
	// Files deliberately contain no ANSI codes and never redirect process stdout.
	return writeTextFile(outputFile, renderResultPage(results, count, startAt, true, query))
}
