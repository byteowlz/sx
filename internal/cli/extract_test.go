package cli

import (
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTMLExtractionGzipFixture(t *testing.T) {
	body := "<html><body><article>Fixture article</article></body></html>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("HTML extraction lost its request headers")
		}
		w.Header().Set("Content-Encoding", "gzip")
		writer := gzip.NewWriter(w)
		fmt.Fprint(writer, body)
		writer.Close()
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "page.html")
	results := []SearchResult{{Title: "Fixture", URL: server.URL}}
	if err := printHTMLOnly(results, path, getDefaultConfig()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), body) || !strings.Contains(string(data), "<!-- Title: Fixture -->") {
		t.Fatalf("HTML extraction changed its output: %s", data)
	}
}

func TestMarkdownExtractionFixture(t *testing.T) {
	paragraph := strings.Repeat("A fixture article explains safe and predictable command-line workflows. ", 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<html><head><title>Fixture article</title></head><body><article><h2>Fixture details</h2><p>%s</p></article></body></html>", paragraph)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "article.md")
	results := []SearchResult{{Title: "Fixture", URL: server.URL}}
	if err := printTextOnly(results, path, getDefaultConfig()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "Title: Fixture") || !strings.Contains(text, "## Fixture details") || !strings.Contains(text, "safe and predictable") || strings.Contains(text, "<article>") {
		t.Fatalf("Markdown extraction lost article content: %s", text)
	}
}
