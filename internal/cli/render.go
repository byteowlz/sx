package cli

import (
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/fatih/color"
)

const maxContentWords = 128

// Every output path uses the same per-result renderer. Color is configured on
// each formatter, never by changing fatih/color's process-wide NoColor flag.
func resultColor(noColor bool, attrs ...color.Attribute) *color.Color {
	c := color.New(attrs...)
	if noColor {
		c.DisableColor()
	}
	return c
}

func printResults(results []SearchResult, count, startAt int, expand, noColor bool, query string) {
	fmt.Print(renderResultPage(results, count, startAt, noColor, query))
}

func renderResultPage(results []SearchResult, count, startAt int, noColor bool, query string) string {
	end := min(startAt+count, len(results))
	bold := resultColor(noColor, color.FgWhite, color.Bold)
	heading := fmt.Sprintf("\nQuery: %s\n\n\n", bold.Sprint(query))
	return heading + renderedResultsAt(results[startAt:end], noColor, "", startAt)
}

func renderedResults(results []SearchResult, noColor bool, engine string) string {
	return renderedResultsAt(results, noColor, engine, 0)
}

func renderedResultsAt(results []SearchResult, noColor bool, engine string, startAt int) string {
	cyan := resultColor(noColor, color.FgCyan)
	green := resultColor(noColor, color.FgGreen, color.Bold)
	yellow := resultColor(noColor, color.FgYellow)
	dim := resultColor(noColor, color.FgHiBlack)
	var out strings.Builder
	for i, result := range results {
		title := result.Title
		if title == "" {
			title = "No title"
		}
		if len(title) > 70 {
			title = title[:67] + "..."
		}
		fmt.Fprintf(&out, " %s %s %s\n", cyan.Sprintf("%2d.", startAt+i+1), green.Sprint(title), yellow.Sprintf("[%s]", extractDomain(result.URL)))
		if result.URL != "" {
			fmt.Fprintf(&out, "     %s\n", result.URL)
		}
		if result.Content != "" {
			for _, line := range wrapText(formatContent(result.Content), getTerminalWidth()-5) {
				fmt.Fprintf(&out, "     %s\n", line)
			}
		}
		if result.Engine == "" {
			result.Engine = engine
		}
		writeCategorySpecific(&out, result, dim)
		out.WriteString(enginesText(result, dim))
		out.WriteByte('\n')
	}
	return out.String()
}

func categoryFieldsText(result SearchResult, dim *color.Color) string {
	fields := []struct{ label, value string }{
		{"Published", result.PublishedDate}, {"Journal", result.Journal},
		{"Publisher", result.Publisher}, {"Author", result.Author},
		{"Size", result.FileSize}, {"Size", result.Size},
		{"Source", result.Source}, {"Image", result.ImgSrc},
		{"Metadata", result.Metadata},
	}
	var out strings.Builder
	for _, field := range fields {
		if field.value != "" {
			fmt.Fprintf(&out, "     %s\n", dim.Sprintf("[%s]", field.label+": "+field.value))
		}
	}
	return out.String()
}

// enginesText formats the primary engine and any additional engines once.
func enginesText(result SearchResult, dim *color.Color) string {
	engines := make([]string, len(result.Engines))
	copy(engines, result.Engines)

	if result.Engine != "" {
		for i, engine := range engines {
			if engine == result.Engine {
				engines = append(engines[:i], engines[i+1:]...)
				break
			}
		}
	}

	text := ""
	if result.Engine != "" {
		text = result.Engine
		if len(engines) > 0 {
			text += ", " + strings.Join(engines, ", ")
		}
	} else if len(engines) > 0 {
		text = strings.Join(engines, ", ")
	}
	if text == "" {
		return ""
	}
	return "     " + dim.Sprintf("[%s]", text) + "\n"
}

func extractDomain(urlStr string) string {
	if urlStr == "" {
		return ""
	}

	parts := strings.Split(urlStr, "//")
	if len(parts) > 1 {
		return strings.Split(parts[1], "/")[0]
	}
	return strings.Split(parts[0], "/")[0]
}

func formatContent(content string) string {
	// Simple HTML to text conversion
	content = html.UnescapeString(content)

	// Remove HTML tags
	re := regexp.MustCompile(`<[^>]*>`)
	content = re.ReplaceAllString(content, "")

	// Limit word count
	words := strings.Fields(content)
	if len(words) > maxContentWords {
		words = words[:maxContentWords]
		content = strings.Join(words, " ") + " ..."
	} else {
		content = strings.Join(words, " ")
	}

	return strings.TrimSpace(content)
}

func wrapText(text string, width int) []string {
	if width <= 0 {
		width = 80
	}

	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{}
	}

	var lines []string
	var currentLine strings.Builder

	for _, word := range words {
		if currentLine.Len() == 0 {
			currentLine.WriteString(word)
		} else if currentLine.Len()+1+len(word) <= width {
			currentLine.WriteString(" " + word)
		} else {
			lines = append(lines, currentLine.String())
			currentLine.Reset()
			currentLine.WriteString(word)
		}
	}

	if currentLine.Len() > 0 {
		lines = append(lines, currentLine.String())
	}

	return lines
}

func getTerminalWidth() int {
	// Simple fallback - in a real implementation you'd use syscalls
	return 80
}

func writeCategorySpecific(out io.Writer, result SearchResult, dim *color.Color) {
	switch result.Category {
	case "news":
		if result.PublishedDate != "" {
			if date := parseDate(result.PublishedDate); date != nil {
				fmt.Fprintf(out, "     %s\n", dim.Sprint(date.Format("January 2, 2006")))
			}
		}

	case "images":
		if result.Source != "" || result.Resolution != "" {
			fmt.Fprintf(out, "     %s %s\n",
				dim.Sprint(result.Resolution),
				dim.Sprint(result.Source))
		}
		if result.ImgSrc != "" {
			fmt.Fprintf(out, "     %s\n", result.ImgSrc)
		}

	case "videos", "music":
		var parts []string
		if result.Length != nil {
			if lengthStr := formatLength(result.Length); lengthStr != "" {
				parts = append(parts, lengthStr)
			}
		}
		if result.Author != "" {
			parts = append(parts, result.Author)
		}
		if len(parts) > 0 {
			fmt.Fprintf(out, "     %s\n", dim.Sprint(strings.Join(parts, " ")))
		}

	case "map":
		if result.Address != nil {
			writeAddress(out, result.Address)
		}
		if result.Longitude != 0 || result.Latitude != 0 {
			fmt.Fprintf(out, "     %s\n", dim.Sprintf("%.6f, %.6f", result.Latitude, result.Longitude))
		}

	case "science":
		var parts []string
		if result.PublishedDate != "" {
			if date := parseDate(result.PublishedDate); date != nil {
				parts = append(parts, date.Format("January 2, 2006"))
			}
		}
		if result.Journal != "" {
			parts = append(parts, result.Journal)
		}
		if result.Publisher != "" {
			parts = append(parts, result.Publisher)
		}
		if len(parts) > 0 {
			fmt.Fprintf(out, "     %s\n", dim.Sprint(strings.Join(parts, " ")))
		}

	case "files":
		if result.Template == "torrent.html" {
			if result.MagnetLink != "" {
				fmt.Fprintf(out, "     %s\n", dim.Sprint(result.MagnetLink))
			}
			fmt.Fprintf(out, "     %s ↑%d seeders, ↓%d leechers\n",
				dim.Sprint(result.FileSize), result.Seed, result.Leech)
		} else if result.Template == "files.html" {
			fmt.Fprintf(out, "     %s %s\n", dim.Sprint(result.Size), dim.Sprint(result.Metadata))
		}

	case "social media":
		if result.PublishedDate != "" {
			if date := parseDate(result.PublishedDate); date != nil {
				fmt.Fprintf(out, "     %s\n", dim.Sprint(date.Format("January 2, 2006")))
			}
		}
	default:
		fmt.Fprint(out, categoryFieldsText(result, dim))
	}
}

func writeAddress(out io.Writer, address map[string]interface{}) {
	var parts []string

	if houseNumber, ok := address["house_number"].(string); ok && houseNumber != "" {
		parts = append(parts, houseNumber)
	}
	if road, ok := address["road"].(string); ok && road != "" {
		parts = append(parts, road)
	}

	if len(parts) > 0 {
		fmt.Fprintf(out, "     %s\n", strings.Join(parts, " "))
	}

	var cityParts []string
	if locality, ok := address["locality"].(string); ok && locality != "" {
		cityParts = append(cityParts, locality)
	}
	if postcode, ok := address["postcode"].(string); ok && postcode != "" {
		cityParts = append(cityParts, postcode)
	}

	if len(cityParts) > 0 {
		fmt.Fprintf(out, "     %s\n", strings.Join(cityParts, ", "))
	}

	if country, ok := address["country"].(string); ok && country != "" {
		fmt.Fprintf(out, "     %s\n", country)
	}
}

func formatLength(length interface{}) string {
	switch v := length.(type) {
	case float64:
		minutes := int(v / 60)
		seconds := int(v) % 60
		return fmt.Sprintf("%02d:%02d", minutes, seconds)
	case string:
		return v
	default:
		return ""
	}
}

func parseDate(dateStr string) *time.Time {
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
		"2006-01-02",
		"January 2, 2006",
		"Jan 2, 2006",
	}

	dateStr = strings.TrimSpace(dateStr)
	if dateStr == "" {
		return nil
	}

	for _, layout := range layouts {
		if date, err := time.Parse(layout, dateStr); err == nil {
			return &date
		}
	}

	return nil
}
