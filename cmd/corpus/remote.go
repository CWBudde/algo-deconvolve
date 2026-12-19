package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// blockSize is the unit in which a remote file is requested and cached.
	blockSize = 8 << 20
	// maxBlocks bounds the cache; a sequential reader needs one block, the zip
	// directory scan a few.
	maxBlocks   = 6
	httpTries   = 4
	userAgent   = "algo-deconvolve-corpus/1.0"
	httpTimeout = 10 * time.Minute
)

var errNoRangeSupport = errors.New("server ignored the range request")

// rangeReader is an io.ReaderAt over an HTTP resource that supports range
// requests. It lets archive/zip read single members of a multi-gigabyte
// archive without downloading the archive.
type rangeReader struct {
	url    string
	size   int64
	client *http.Client

	mu     sync.Mutex
	blocks map[int64][]byte
	order  []int64
	bytes  int64
}

func newRangeReader(url string) (*rangeReader, error) {
	r := &rangeReader{
		url:    url,
		client: &http.Client{Timeout: httpTimeout},
		blocks: make(map[int64][]byte),
	}

	// A one-byte range request yields the total size in Content-Range and
	// proves that ranges work, which a HEAD request does not.
	resp, err := r.get(0, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	_, total, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	if !ok {
		return nil, fmt.Errorf("%s: no Content-Range header", url)
	}

	r.size, err = strconv.ParseInt(total, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s: bad Content-Range %q: %w", url, total, err)
	}

	return r, nil
}

func (r *rangeReader) get(first, last int64) (*http.Response, error) {
	var lastErr error

	for try := range httpTries {
		if try > 0 {
			time.Sleep(time.Duration(try) * 2 * time.Second)
		}

		req, err := http.NewRequest(http.MethodGet, r.url, nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}

		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", first, last))

		resp, err := r.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		switch {
		case resp.StatusCode == http.StatusPartialContent:
			return resp, nil
		case resp.StatusCode == http.StatusOK:
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%s: %w", r.url, errNoRangeSupport)
		case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
			_ = resp.Body.Close()

			lastErr = fmt.Errorf("%s: %s", r.url, resp.Status)
		default:
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%s: %s", r.url, resp.Status)
		}
	}

	return nil, fmt.Errorf("giving up after %d tries: %w", httpTries, lastErr)
}

func (r *rangeReader) block(idx int64) ([]byte, error) {
	if b, ok := r.blocks[idx]; ok {
		return b, nil
	}

	first := idx * blockSize
	last := min(first+blockSize, r.size) - 1

	var (
		data    []byte
		lastErr error
	)

	// The body can break mid-transfer on a long download, so the read is
	// retried as well as the request.
	for range httpTries {
		resp, err := r.get(first, last)
		if err != nil {
			return nil, err
		}

		data, lastErr = io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if lastErr == nil && int64(len(data)) != last-first+1 {
			lastErr = fmt.Errorf("%s: short block, got %d bytes", r.url, len(data))
		}

		if lastErr == nil {
			break
		}
	}

	if lastErr != nil {
		return nil, lastErr
	}

	r.bytes += int64(len(data))
	r.blocks[idx] = data
	r.order = append(r.order, idx)

	if len(r.order) > maxBlocks {
		delete(r.blocks, r.order[0])
		r.order = r.order[1:]
	}

	return data, nil
}

// ReadAt implements io.ReaderAt.
func (r *rangeReader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := 0

	for n < len(p) {
		pos := off + int64(n)
		if pos >= r.size {
			return n, io.EOF
		}

		b, err := r.block(pos / blockSize)
		if err != nil {
			return n, err
		}

		n += copy(p[n:], b[pos%blockSize:])
	}

	return n, nil
}

// downloaded reports how many bytes were transferred so far.
func (r *rangeReader) downloaded() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.bytes
}
