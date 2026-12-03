package checks

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// A Binary is a tool that is not a Go program, so `go run` cannot run it. It
// is pinned as one release archive per platform, each with its SHA-256.
type Binary struct {
	// Name names the tool in messages and in the cache, such as "oxfmt".
	Name string
	// Version is the release version, for messages.
	Version string
	// Assets maps a platform, as GOOS/GOARCH, to its release archive.
	Assets map[string]Asset
}

// An Asset is one platform's release archive: a .tar.gz that holds the tool.
type Asset struct {
	// URL is where the archive downloads from.
	URL string
	// SHA256 is the archive's SHA-256, in hex.
	SHA256 string
	// Member is the path of the tool's executable inside the archive.
	Member string
}

// platform is the GOOS/GOARCH that DownloadRun picks an asset for. Tests
// replace it.
var platform = runtime.GOOS + "/" + runtime.GOARCH

// cacheDir is the user cache directory the downloads are kept in. Tests
// replace it.
var cacheDir = os.UserCacheDir

// httpClient downloads the release archives.
var httpClient = &http.Client{Timeout: 5 * time.Minute}

// DownloadRun runs a pinned release binary with its output streamed and
// returns the tool's exit status, 0 on success.
//
// The first run on a machine downloads the archive for this platform,
// verifies its SHA-256, extracts the tool and caches it under the user cache
// directory. Later runs reuse the cached tool. It fails with status -1 when
// this platform has no pinned asset, the download or its checksum fails, or
// the tool does not start.
func DownloadRun(b Binary, args ...string) (status int, err error) {
	path, err := b.install()
	if err != nil {
		return -1, err
	}
	cmd := exec.Command(path, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = run(cmd)
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), err
	}
	if err != nil {
		return -1, fmt.Errorf("%s: %w", b.Name, err)
	}
	return 0, nil
}

// install returns the path of the cached tool, and downloads it first when
// it is not in the cache. The cache path holds the archive's checksum, so a
// new pin never reuses an old download.
func (b Binary) install() (string, error) {
	asset, ok := b.Assets[platform]
	if !ok {
		supported := make([]string, 0, len(b.Assets))
		for p := range b.Assets {
			supported = append(supported, p)
		}
		slices.Sort(supported)
		return "", fmt.Errorf("%s %s has no pinned build for %s; the pinned builds are %s",
			b.Name, b.Version, platform, strings.Join(supported, ", "))
	}
	base, err := cacheDir()
	if err != nil {
		return "", fmt.Errorf("%s: finding the user cache directory: %w", b.Name, err)
	}
	path := filepath.Join(base, "project-standards", b.Name+"-"+asset.SHA256, b.Name)
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return path, nil
	}
	fmt.Fprintf(os.Stderr, "downloading %s %s for %s\n", b.Name, b.Version, platform)
	archive, err := download(asset.URL)
	if err != nil {
		return "", fmt.Errorf("%s: %w", b.Name, err)
	}
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); got != asset.SHA256 {
		return "", fmt.Errorf("%s: checksum mismatch for %s: got sha256 %s, want %s",
			b.Name, asset.URL, got, asset.SHA256)
	}
	tool, err := extract(archive, asset.Member)
	if err != nil {
		return "", fmt.Errorf("%s: %s: %w", b.Name, asset.URL, err)
	}
	if err := writeExecutable(path, tool); err != nil {
		return "", fmt.Errorf("%s: caching the tool: %w", b.Name, err)
	}
	return path, nil
}

// download fetches url and returns the response body.
func download(url string) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", url, err)
	}
	return body, nil
}

// extract returns the content of the regular file member in a .tar.gz.
func extract(archive []byte, member string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("the archive holds no file %s", member)
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && strings.TrimPrefix(hdr.Name, "./") == member {
			return io.ReadAll(tr)
		}
	}
}

// writeExecutable writes content to path with execute permission. It writes a
// temporary file next to path first and renames it, so a run that stops part
// way never leaves a partial tool at path.
func writeExecutable(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, content, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
