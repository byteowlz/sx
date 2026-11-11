package backends

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const imageFixture = `{"results":[
 {"title":"Synthetic landscape","url":"https://example.com/article","img_src":"https://img.example.com/full.jpg","thumbnail_src":"https://img.example.com/thumb.jpg","width":1200,"height":800,"engine":"fixture"},
 {"title":"Not an image","url":"https://example.com/web"}
]}`

const openserpImageFixture = `{"meta":{"engines_responded":["google"],"engines_failed":[]},"results":[
 {"title":"Synthetic landscape","type":"image","engine":"google",
  "image":{"url":"https://img.example.com/full.jpg","thumbnail":"https://img.example.com/thumb.jpg","width":1200,"height":800},
  "source":{"page_url":"https://example.com/article","domain":"example.com"}}
]}`

func imageOptions() SearchOptions {
	return SearchOptions{Query: "landscape", Categories: []string{"images"}, NumResults: 5,
		PageNo: 2, SafeSearch: "none", Language: "en", Site: "example.com"}
}

func assertImageResult(t *testing.T, results []SearchResult) {
	t.Helper()
	if len(results) != 1 {
		t.Fatalf("expected one usable image, got %+v", results)
	}
	r := results[0]
	if r.ImgSrc != "https://img.example.com/full.jpg" || r.URL != "https://example.com/article" ||
		r.ThumbnailSrc != "https://img.example.com/thumb.jpg" || r.Width != 1200 || r.Height != 800 ||
		r.Resolution != "1200x800" || r.Category != "images" || r.Template != "images.html" {
		t.Fatalf("image metadata lost or confused with source page: %+v", r)
	}
}

func TestSearxngImagesContract(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		t.Run(method, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				for key, want := range map[string]string{"categories": "images", "pageno": "2", "format": "json", "safesearch": "0", "q": "site:example.com landscape", "language": "en"} {
					if got := r.Form.Get(key); got != want {
						t.Errorf("%s = %q, want %q", key, got, want)
					}
				}
				fmt.Fprint(w, imageFixture)
			}))
			defer server.Close()
			backend := NewSearxngBackend(server.URL, "", "", method, time.Second, false, false)
			results, err := backend.SearchImages(imageOptions())
			if err != nil {
				t.Fatal(err)
			}
			assertImageResult(t, results)
		})
	}
}

func TestOpenserpImagesEndpointAndMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mega/image" {
			t.Errorf("image query hit web endpoint: %s", r.URL.Path)
		}
		for key, want := range map[string]string{"engines": "google", "text": "landscape", "limit": "5", "start": "5", "lang": "en", "site": "example.com"} {
			if r.URL.Query().Get(key) != want {
				t.Errorf("%s = %q, want %q", key, r.URL.Query().Get(key), want)
			}
		}
		fmt.Fprint(w, openserpImageFixture)
	}))
	defer server.Close()
	backend := NewOpenserpBackend(server.URL, nil, time.Second, false)
	results, err := backend.SearchImages(imageOptions())
	if err != nil {
		t.Fatal(err)
	}
	assertImageResult(t, results)
	if results[0].Engine != "openserp" || results[0].Engines[0] != "google" || results[0].Source != "example.com" {
		t.Fatalf("image attribution lost: %+v", results[0])
	}
}

func TestOpenserpImagesNeverSilentlyWeakenSafeSearch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unsupported safe-search policy must be rejected before a request")
	}))
	defer server.Close()
	for _, policy := range []string{"strict", "moderate"} {
		opts := imageOptions()
		opts.SafeSearch = policy
		_, err := NewOpenserpBackend(server.URL, nil, time.Second, false).SearchImages(opts)
		var backendErr *BackendError
		if !errors.As(err, &backendErr) || backendErr.Code != ErrCodeUnsupported {
			t.Fatalf("policy %s silently ignored: %v", policy, err)
		}
	}
}

func TestImageFallbackSkipsWebOnlyBackends(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[],"unresponsive_engines":[["images","blocked"]]}`)
	}))
	defer broken.Close()
	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, openserpImageFixture)
	}))
	defer working.Close()
	manager := NewManager()
	manager.Register(NewMultiSearxngBackend([]string{broken.URL}, "", "", "GET", time.Second, false, false, SearxngStrategyOrdered))
	manager.Register(&webTrapBackend{t: t})
	manager.Register(NewOpenserpBackend(working.URL, nil, time.Second, false))
	if err := manager.SetPrimary("searxng"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetFallbacks([]string{"web-only", "openserp"}); err != nil {
		t.Fatal(err)
	}
	opts := imageOptions()
	opts.PageNo = 1
	results, name, err := manager.Search(opts)
	if err != nil {
		t.Fatal(err)
	}
	if name != "openserp" {
		t.Fatalf("unexpected image fallback %q", name)
	}
	assertImageResult(t, results)

	_, err = manager.SearchExplicit("web-only", opts)
	var backendErr *BackendError
	if !errors.As(err, &backendErr) || backendErr.Code != ErrCodeUnsupported {
		t.Fatalf("explicit unsupported image backend: %v", err)
	}
}

type webTrapBackend struct{ t *testing.T }

func (*webTrapBackend) Name() string      { return "web-only" }
func (*webTrapBackend) IsAvailable() bool { return true }
func (b *webTrapBackend) Search(SearchOptions) ([]SearchResult, error) {
	b.t.Error("image request must never invoke web-only search")
	return []SearchResult{{URL: "https://example.com/web"}}, nil
}

func TestImageInstanceFailoverRejectsWebRows(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[{"url":"https://example.com/not-an-image"}]}`)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, imageFixture)
	}))
	defer good.Close()
	for _, strategy := range []string{SearxngStrategyOrdered, SearxngStrategyParallelFastest} {
		cluster := NewMultiSearxngBackend([]string{bad.URL, good.URL}, "", "", "GET", time.Second, false, false, strategy)
		results, err := cluster.SearchImages(imageOptions())
		if err != nil {
			t.Fatal(err)
		}
		assertImageResult(t, results)
	}
}

func TestNormalizeImagesRejectsUnsafeAndMalformedURLs(t *testing.T) {
	for _, value := range []string{"", "javascript:alert(1)", "file:///tmp/photo.jpg", "data:image/png;base64,eA==", "https:///missing-host"} {
		_, err := normalizeImages("fixture", []SearchResult{{ImgSrc: value}})
		if err == nil {
			t.Errorf("accepted unsafe/non-image URL %q", value)
		}
	}
	results, err := normalizeImages("fixture", nil)
	if err != nil || results == nil {
		t.Fatalf("empty success must be [], not error or null: %+v / %v", results, err)
	}
	results, err = normalizeImages("fixture", []SearchResult{{ImgSrc: "https://example.com/image.png", URL: "javascript:alert(1)", ThumbnailSrc: "file:///tmp/local", Width: -1}})
	if err != nil || results[0].URL != "" || results[0].ThumbnailSrc != "" || results[0].Width != 0 {
		t.Fatalf("unsafe optional metadata retained: %+v / %v", results, err)
	}
}

func TestImageFailuresAndMixedCategories(t *testing.T) {
	for _, response := range []string{
		`{"meta":{"engines_failed":["google"]},"results":[]}`,
		`{"results":[{"title":"wrong schema","url":"https://example.com/web"}]}`,
		`{}`,
		`{"results":null}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, response)
		}))
		backend := NewOpenserpBackend(server.URL, nil, time.Second, false)
		_, err := searchBackend(backend, imageOptions())
		server.Close()
		if err == nil {
			t.Fatalf("invalid image success: %s", response)
		}
	}
	opts := imageOptions()
	opts.Categories = []string{"images", "general"}
	_, err := searchBackend(&webTrapBackend{t: t}, opts)
	if err == nil || !strings.Contains(err.Error(), "separately") {
		t.Fatalf("mixed category query silently reduced: %v", err)
	}
}
