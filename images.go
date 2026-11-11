package main

import (
	"fmt"

	"github.com/byteowlz/sx/backends"
)

func validateImageOptions(opts SearchOptions) error {
	if !backends.IsImageSearch(backends.SearchOptions{Categories: opts.Categories}) {
		return nil
	}
	if len(opts.Categories) != 1 {
		return fmt.Errorf("search images separately from other categories")
	}
	if opts.TextOnly || opts.HTMLOnly {
		return fmt.Errorf("image search cannot be combined with --text or --html; use --json or --links-only")
	}
	return nil
}

// Emit the upstream image asset, not its containing web page or the separate
// thumbnail field. Providers may still supply proxy assets rather than originals.
// JSON retains all three separately for consumers such as Oqto.
func resultLink(result SearchResult) string {
	if result.Category == "images" {
		return result.ImgSrc
	}
	return result.URL
}
