package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	openserpRepo     = "karust/openserp"
	openserpBinName  = "openserp"
	defaultBinDir    = ".local/bin"
	setupHTTPTimeout = 60 * time.Second
)

// githubAPIBase is a var so tests can point the installer at a fake API and
// exercise the real download/verify/extract path end to end.
var githubAPIBase = "https://api.github.com"

// githubAsset is the slice of the GitHub release API sx consumes.
type githubAsset struct {
	Name               string `json:"name"`
	Digest             string `json:"digest"` // "sha256:..." (empty on older uploads)
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

// fetchRelease resolves the release to install. Empty tag = latest.
func fetchRelease(client *http.Client, tag string) (*githubRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", githubAPIBase, openserpRepo)
	if tag != "" {
		url = fmt.Sprintf("%s/repos/%s/releases/tags/%s", githubAPIBase, openserpRepo, tag)
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("resolving release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("resolving release: HTTP %d", resp.StatusCode)
	}

	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decoding release: %w", err)
	}
	if rel.TagName == "" {
		return nil, errors.New("release has no tag")
	}
	return &rel, nil
}

// installOpenserp downloads the platform tarball, verifies its sha256 against
// the digest GitHub reports, extracts the binary and installs it.
func installOpenserp(client *http.Client, rel *githubRelease, binDir string) (path string, version string, err error) {
	assetName := fmt.Sprintf("%s-%s-%s-%s.tgz", openserpBinName, runtime.GOOS, runtime.GOARCH, strings.TrimPrefix(rel.TagName, "v"))

	var asset *githubAsset
	for i := range rel.Assets {
		if rel.Assets[i].Name == assetName {
			asset = &rel.Assets[i]
			break
		}
	}
	if asset == nil {
		return "", "", fmt.Errorf("no release asset %q (available: %d assets)", assetName, len(rel.Assets))
	}

	req, err := http.NewRequest(http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("downloading %s: %w", asset.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("downloading %s: HTTP %d", asset.Name, resp.StatusCode)
	}

	var buf bytes.Buffer
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(&buf, hasher), resp.Body); err != nil {
		return "", "", fmt.Errorf("reading %s: %w", asset.Name, err)
	}

	// Verify against GitHub's digest when present. This proves the download
	// matches the published artifact (transport integrity); it is not a
	// supply-chain signature.
	if asset.Digest != "" {
		want := strings.TrimPrefix(asset.Digest, "sha256:")
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != want {
			return "", "", fmt.Errorf("sha256 mismatch for %s: got %s want %s", asset.Name, got, want)
		}
	}

	bin, err := extractBinaryFromTGZ(buf.Bytes(), openserpBinName)
	if err != nil {
		return "", "", err
	}

	if binDir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", "", fmt.Errorf("resolving home: %w", herr)
		}
		binDir = filepath.Join(home, defaultBinDir)
	}
	if mkErr := os.MkdirAll(binDir, 0o755); mkErr != nil {
		return "", "", mkErr
	}

	dst := filepath.Join(binDir, openserpBinName)
	if writeErr := os.WriteFile(dst, bin, 0o755); writeErr != nil {
		return "", "", writeErr
	}

	if !isOnPATH(binDir) {
		fmt.Fprintf(os.Stderr, "Note: %s is not on PATH; add it to use the openserp command directly.\n", binDir)
	}

	version = binaryVersion(dst)
	return dst, version, nil
}

// extractBinaryFromTGZ pulls the openserp binary out of a gzipped tarball,
// wherever in the tree it sits.
func extractBinaryFromTGZ(data []byte, binName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("tarball: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tarball: %w", err)
		}
		if filepath.Base(hdr.Name) != binName || hdr.Typeflag != tar.TypeReg {
			continue
		}
		out, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", hdr.Name, err)
		}
		return out, nil
	}
	return nil, fmt.Errorf("no %s binary inside tarball", binName)
}
