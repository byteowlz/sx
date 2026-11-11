package backends

import (
	"fmt"
	"net/url"
	"slices"
)

// IsImageSearch covers both --images and --categories images. Image-only
// routing also applies to mixed categories so a fallback never drops images.
func IsImageSearch(opts SearchOptions) bool {
	return slices.Contains(opts.Categories, "images")
}

func searchBackend(backend SearchBackend, opts SearchOptions) ([]SearchResult, error) {
	if !IsImageSearch(opts) {
		return backend.Search(opts)
	}
	if len(opts.Categories) != 1 {
		return nil, unsupportedImages(backend.Name(), "images must be searched separately from other categories")
	}
	images, ok := backend.(ImageSearchBackend)
	if !ok {
		return nil, unsupportedImages(backend.Name(), "image search is not supported")
	}
	results, err := images.SearchImages(opts)
	if err != nil {
		return nil, err
	}
	return normalizeImages(backend.Name(), results)
}

func unsupportedImages(backend, reason string) *BackendError {
	return &BackendError{Backend: backend, Err: fmt.Errorf("%s", reason), Code: ErrCodeUnsupported}
}

// Keep only image hits with usable asset URLs. Source-page URLs stay in URL;
// image bytes are never fetched here. Web-only/ad rows cannot satisfy a query.
func normalizeImages(backend string, results []SearchResult) ([]SearchResult, error) {
	out := make([]SearchResult, 0, len(results))
	for _, result := range results {
		if !imageHTTPURL(result.ImgSrc) {
			continue
		}
		result.Category = "images"
		result.Template = "images.html"
		if !imageHTTPURL(result.URL) {
			result.URL = ""
		}
		if !imageHTTPURL(result.ThumbnailSrc) {
			result.ThumbnailSrc = ""
		}
		result.Width = max(result.Width, 0)
		result.Height = max(result.Height, 0)
		if result.Resolution == "" && result.Width > 0 && result.Height > 0 {
			result.Resolution = fmt.Sprintf("%dx%d", result.Width, result.Height)
		}
		out = append(out, result)
	}
	if len(results) > 0 && len(out) == 0 {
		return nil, &BackendError{Backend: backend, Code: ErrCodeInvalidResponse,
			Err: fmt.Errorf("image response contained no usable HTTP(S) image URLs")}
	}
	return out, nil
}

func imageHTTPURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
}

func (s *SearxngBackend) SearchImages(opts SearchOptions) ([]SearchResult, error) {
	opts.Categories = []string{"images"}
	results, err := s.Search(opts)
	if err != nil {
		return nil, err
	}
	return normalizeImages(s.Name(), results)
}

func (m *MultiSearxngBackend) SearchImages(opts SearchOptions) ([]SearchResult, error) {
	opts.Categories = []string{"images"}
	return m.Search(opts)
}

func (o *OpenserpBackend) SearchImages(opts SearchOptions) ([]SearchResult, error) {
	opts.Categories = []string{"images"}
	return o.Search(opts)
}
