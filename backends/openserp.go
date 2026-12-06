package backends

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// OpenserpBackend talks to a self-hosted OpenSERP instance
// (github.com/karust/openserp), which renders Google/Bing/DDG SERPs through a
// browser pool and serves them as JSON. It is opt-in: unlike the keyless
// scrapers it requires running infrastructure (OpenSERP + Chrome), so it never
// enters the default fallback chain.
//
// Endpoint: GET {base}/mega/search with engines=<configured engines>; the mega
// endpoint merges and dedupes across engines and reports per-engine failures in
// meta, which maps onto sx's degraded-error semantics.
type OpenserpBackend struct {
	BaseURL     string
	Engines     []string
	Timeout     time.Duration
	NoVerifySSL bool
	client      *http.Client
	resolveURL  func() (string, error)
}

// NewOpenserpBackend creates a new OpenSERP backend. engines defaults to
// Google when empty; OpenSERP's Bing/DDG lanes add ads and homepage noise, so
// Google-only is the useful default (measured 2026-10-22, see session eval).
func NewOpenserpBackend(baseURL string, engines []string, timeout time.Duration, noVerifySSL bool) *OpenserpBackend {
	if len(engines) == 0 {
		engines = []string{"google"}
	}

	client := &http.Client{Timeout: timeout}
	if noVerifySSL {
		client.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
	}

	return &OpenserpBackend{
		BaseURL:     baseURL,
		Engines:     engines,
		Timeout:     timeout,
		NoVerifySSL: noVerifySSL,
		client:      client,
	}
}

// NewOnDemandOpenserpBackend resolves a managed loopback endpoint only after
// a query reaches this backend and passes capability checks. The caller owns
// startup synchronization and lifetime; resolveURL may be called concurrently.
func NewOnDemandOpenserpBackend(resolveURL func() (string, error), engines []string, timeout time.Duration) *OpenserpBackend {
	o := NewOpenserpBackend("", engines, timeout, false)
	o.resolveURL = resolveURL
	o.client.Transport = &http.Transport{}
	o.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return o
}

func (o *OpenserpBackend) Name() string { return "openserp" }

// IsAvailable checks the URL is configured and parseable, mirroring the
// SearXNG backend. Reachability is not probed: a dead instance must surface as
// a search error (driving fallback), not as a silently missing backend.
func (o *OpenserpBackend) IsAvailable() bool {
	if o.resolveURL != nil {
		return true
	}
	if o.BaseURL == "" {
		return false
	}
	u, err := url.Parse(o.BaseURL)
	return err == nil && u.Scheme != "" && u.Host != ""
}

// openserpResult is one organic result from the mega envelope.
type openserpResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Engine  string `json:"engine"`
	Domain  string `json:"domain"`
	Image   struct {
		URL       string `json:"url"`
		Thumbnail string `json:"thumbnail"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"image"`
	Source struct {
		PageURL string `json:"page_url"`
		Domain  string `json:"domain"`
	} `json:"source"`
}

// openserpMeta carries per-engine outcome; engines_failed distinguishes a
// degraded instance from a genuinely result-less query.
type openserpMeta struct {
	EnginesResponded []string `json:"engines_responded"`
	EnginesFailed    []string `json:"engines_failed"`
}

type openserpEnvelope struct {
	Results []openserpResult `json:"results"`
	Meta    openserpMeta     `json:"meta"`
	Error   string           `json:"error"`
	Message string           `json:"message"`
}

func (o *OpenserpBackend) Search(opts SearchOptions) ([]SearchResult, error) {
	if !o.IsAvailable() {
		return nil, &BackendError{
			Backend: o.Name(),
			Err:     fmt.Errorf("OpenSERP URL not configured"),
			Code:    ErrCodeUnavailable,
		}
	}

	endpoint, err := o.searchEndpoint(opts)
	if err != nil {
		return nil, err
	}
	baseURL := o.BaseURL
	if o.resolveURL != nil {
		baseURL, err = o.resolveURL()
		if err != nil {
			return nil, o.wrap(err, ErrCodeUnavailable)
		}
	}
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + endpoint)
	if err != nil {
		return nil, &BackendError{
			Backend: o.Name(),
			Err:     fmt.Errorf("invalid OpenSERP URL: %v", err),
			Code:    ErrCodeInvalidResponse,
		}
	}

	q := u.Query()
	q.Set("text", opts.Query)
	q.Set("engines", strings.Join(o.Engines, ","))
	q.Set("format", "json")
	q.Set("merge", "1")
	q.Set("dedupe", "1")
	if opts.NumResults > 0 {
		q.Set("limit", strconv.Itoa(opts.NumResults))
	}
	// Pagination is an offset into the merged SERP; page N starts at (N-1)*limit.
	if opts.PageNo > 1 && opts.NumResults > 0 {
		q.Set("start", strconv.Itoa((opts.PageNo-1)*opts.NumResults))
	}
	if opts.Language != "" {
		q.Set("lang", opts.Language)
	}
	if opts.Site != "" {
		q.Set("site", opts.Site)
	}
	if dr := openserpDateRange(opts.TimeRange); dr != "" {
		q.Set("date", dr)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, o.wrap(err, ErrCodeNetwork)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := o.client.Do(req)
	if err != nil {
		return nil, o.wrap(err, ErrCodeNetwork)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, o.wrap(err, ErrCodeInvalidResponse)
	}

	var env openserpEnvelope
	if jsonErr := json.Unmarshal(body, &env); jsonErr != nil {
		// Non-JSON with a non-200 status is the upstream error case (proxies,
		// HTML block pages); report the HTTP status as the backend's code.
		if resp.StatusCode != http.StatusOK {
			return nil, &BackendError{
				Backend: o.Name(),
				Err:     fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateErrBody(body)),
				Code:    resp.StatusCode,
			}
		}
		return nil, o.wrap(fmt.Errorf("failed to parse JSON: %v", jsonErr), ErrCodeInvalidResponse)
	}

	// OpenSERP signals total failure with a 502 envelope (error
	// "all_engines_failed") and per-engine blocks with 4xx/5xx on dedicated
	// endpoints. Either way the caller must fall back.
	if resp.StatusCode != http.StatusOK || env.Error != "" {
		detail := env.Message
		if detail == "" {
			detail = env.Error
		}
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, &BackendError{
			Backend: o.Name(),
			Err:     fmt.Errorf("%s", detail),
			Code:    resp.StatusCode,
		}
	}

	// Empty page with failed engines means the instance could not serve the
	// query (blocked, captcha, upstream refusal) - degraded, not result-less.
	if len(env.Results) == 0 && len(env.Meta.EnginesFailed) > 0 {
		return nil, &BackendError{
			Backend: o.Name(),
			Err:     fmt.Errorf("no results, engines failed: %s", strings.Join(env.Meta.EnginesFailed, ", ")),
			Code:    ErrCodeDegraded,
		}
	}

	if IsImageSearch(opts) && env.Results == nil {
		return nil, o.wrap(fmt.Errorf("image response is missing its results array"), ErrCodeInvalidResponse)
	}
	return o.mapResults(env.Results, IsImageSearch(opts))
}

// searchEndpoint keeps capability/policy decisions separate from HTTP handling.
func (o *OpenserpBackend) searchEndpoint(opts SearchOptions) (string, error) {
	if !IsImageSearch(opts) {
		return "/mega/search", nil
	}
	// The upstream image API has no safe-search control. Never silently weaken
	// a requested filtering policy; callers can choose SearXNG instead.
	if opts.SafeSearch != "" && opts.SafeSearch != "none" {
		return "", unsupportedImages(o.Name(), "image safe-search is unavailable; use SearXNG or explicitly --safe-search none")
	}
	return "/mega/image", nil
}

func (o *OpenserpBackend) mapResults(hits []openserpResult, images bool) ([]SearchResult, error) {
	results := make([]SearchResult, len(hits))
	for i, r := range hits {
		results[i] = SearchResult{
			Title:    r.Title,
			URL:      r.URL,
			Content:  r.Snippet,
			Engine:   o.Name(),
			Engines:  []string{r.Engine},
			Template: "default.html",
		}
		if images {
			results[i].URL = r.Source.PageURL
			results[i].ImgSrc = r.Image.URL
			results[i].ThumbnailSrc = r.Image.Thumbnail
			results[i].Width = r.Image.Width
			results[i].Height = r.Image.Height
			results[i].Source = r.Source.Domain
		}
	}
	if images {
		return normalizeImages(o.Name(), results)
	}
	return results, nil
}

// openserpDateRange converts sx's relative time ranges into OpenSERP's
// absolute YYYYMMDD..YYYYMMDD date filter. Unknown ranges return "" (no
// filter), so the backend never guesses.
func openserpDateRange(timeRange string) string {
	if timeRange == "" {
		return ""
	}
	now := time.Now()
	today := now.Format("20060102")
	var from time.Time
	switch strings.ToLower(timeRange) {
	case "day":
		from = now
	case "week":
		from = now.AddDate(0, 0, -7)
	case "month":
		from = now.AddDate(0, -1, 0)
	case "year":
		from = now.AddDate(-1, 0, 0)
	default:
		return ""
	}
	return from.Format("20060102") + ".." + today
}

func (o *OpenserpBackend) wrap(err error, code int) *BackendError {
	return &BackendError{Backend: o.Name(), Err: err, Code: code}
}

// truncateErrBody keeps backend error bodies readable in failure output.
func truncateErrBody(body []byte) string {
	const max = 200
	s := strings.TrimSpace(string(body))
	if len(s) > max {
		s = s[:max] + "..."
	}
	return s
}
