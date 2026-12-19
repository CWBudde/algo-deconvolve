package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	errManifest      = errors.New("invalid manifest")
	errMemberMissing = errors.New("archive member not found")
)

// manifest is the content of testdata/sources.json.
type manifest struct {
	Sets []dataSet `json:"sets"`
}

// dataSet is one external source with one licence.
type dataSet struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Licence string `json:"licence"`
	// Restricted is empty for material that may be used freely with
	// attribution. Any other value states the restriction; such a set is
	// fetched only when it is named with -set.
	Restricted string    `json:"restricted,omitempty"`
	Record     string    `json:"record"`
	Cite       string    `json:"cite"`
	Note       string    `json:"note,omitempty"`
	Archives   []archive `json:"archives"`
}

// archive is one remote zip file and what to take from it.
type archive struct {
	URL string `json:"url"`
	// Stream marks an archive without a usable central directory. It is read
	// front to back and supports only exact member names.
	Stream bool        `json:"stream,omitempty"`
	Arrays []arrayItem `json:"arrays,omitempty"`
	Files  []fileItem  `json:"files,omitempty"`
}

// arrayItem selects rows of a NumPy array member and writes them as WAV.
type arrayItem struct {
	Member     string `json:"member"`
	Axes       string `json:"axes"`
	Rows       []int  `json:"rows"`
	SampleRate int    `json:"sampleRate"`
	Out        string `json:"out"`
}

// fileItem copies archive members unchanged. Either Member names one file, or
// Match is a regular expression and Out may refer to its groups ($1, ...).
type fileItem struct {
	Member string `json:"member,omitempty"`
	Match  string `json:"match,omitempty"`
	Out    string `json:"out"`

	re *regexp.Regexp
}

func loadManifest(path string) (*manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}

	var m manifest

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	err = dec.Decode(&m)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	for si := range m.Sets {
		for ai := range m.Sets[si].Archives {
			a := &m.Sets[si].Archives[ai]

			for fi := range a.Files {
				f := &a.Files[fi]

				switch {
				case (f.Member == "") == (f.Match == ""):
					return nil, fmt.Errorf("%w: %s: file needs exactly one of member and match", errManifest, a.URL)
				case f.Match != "" && a.Stream:
					return nil, fmt.Errorf("%w: %s: a stream archive needs exact member names", errManifest, a.URL)
				case f.Match != "":
					f.re, err = regexp.Compile(f.Match)
					if err != nil {
						return nil, fmt.Errorf("%w: %s: %w", errManifest, a.URL, err)
					}
				}
			}
		}
	}

	return &m, nil
}

// target returns the output path for an archive member, if the item selects it.
func (f *fileItem) target(name string) (string, bool) {
	if f.re == nil {
		return f.Out, name == f.Member
	}

	idx := f.re.FindStringSubmatchIndex(name)
	if idx == nil {
		return "", false
	}

	return string(f.re.ExpandString(nil, f.Out, name, idx)), true
}

func (it arrayItem) complete(dir string) bool {
	for _, row := range it.Rows {
		if !exists(filepath.Join(dir, arrayOut(it.Out, row, 0))) {
			return false
		}
	}

	return true
}

// complete reports whether everything the archive contributes is on disk.
// A pattern cannot be checked without the member list, so an archive with
// patterns always counts as incomplete and is listed again.
func (a *archive) complete(dir string) bool {
	for _, it := range a.Arrays {
		if !it.complete(dir) {
			return false
		}
	}

	for i := range a.Files {
		if a.Files[i].re != nil || !exists(filepath.Join(dir, a.Files[i].Out)) {
			return false
		}
	}

	return true
}

func fetchArchive(a *archive, dir string, force bool) error {
	if !force && a.complete(dir) {
		fmt.Println("  up to date")
		return nil
	}

	if a.Stream {
		return fetchStream(a, dir, force)
	}

	rr, err := newRangeReader(a.URL)
	if err != nil {
		return err
	}

	zr, err := zip.NewReader(rr, rr.size)
	if err != nil {
		return fmt.Errorf("%s: read zip directory: %w", a.URL, err)
	}

	members := make(map[string]*zip.File, len(zr.File))
	for _, zf := range zr.File {
		members[zf.Name] = zf
	}

	err = fetchFiles(a, zr.File, dir, force)
	if err != nil {
		return err
	}

	for _, it := range a.Arrays {
		if !force && it.complete(dir) {
			continue
		}

		zf, ok := members[it.Member]
		if !ok {
			return fmt.Errorf("%w: %s in %s", errMemberMissing, it.Member, a.URL)
		}

		err = withMember(zf, func(r io.Reader) error { return extractArray(r, it, dir) })
		if err != nil {
			return fmt.Errorf("%s: %w", it.Member, err)
		}
	}

	fmt.Printf("  transferred %.1f MB of %.1f MB\n", mb(rr.downloaded()), mb(rr.size))

	return nil
}

func fetchFiles(a *archive, members []*zip.File, dir string, force bool) error {
	for i := range a.Files {
		found := false

		for _, zf := range members {
			out, ok := a.Files[i].target(zf.Name)
			if !ok {
				continue
			}

			found = true
			dst := filepath.Join(dir, out)

			if !force && exists(dst) {
				continue
			}

			err := withMember(zf, func(r io.Reader) error {
				return writeAtomic(dst, func(f *os.File) error {
					_, err := io.Copy(f, r)
					return err
				})
			})
			if err != nil {
				return fmt.Errorf("%s: %w", zf.Name, err)
			}

			fmt.Printf("  %s\n", out)
		}

		if !found {
			return fmt.Errorf("%w: %s%s in %s", errMemberMissing, a.Files[i].Member, a.Files[i].Match, a.URL)
		}
	}

	return nil
}

func withMember(zf *zip.File, use func(io.Reader) error) error {
	rc, err := zf.Open()
	if err != nil {
		return fmt.Errorf("open member: %w", err)
	}

	err = use(rc)
	if cerr := rc.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("close member: %w", cerr)
	}

	return err
}

// fetchStream handles an archive that has to be read front to back. It stops
// reading as soon as the last wanted member is complete.
func fetchStream(a *archive, dir string, force bool) error {
	wanted := make(map[string]string)

	for i := range a.Files {
		dst := filepath.Join(dir, a.Files[i].Out)
		if force || !exists(dst) {
			wanted[a.Files[i].Member] = dst
		}
	}

	src, err := openStream(a.URL)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	var (
		buf      bytes.Buffer
		current  string
		writeErr error
	)

	// flush stores the member that the walk has just finished.
	flush := func() {
		if current == "" || writeErr != nil {
			return
		}

		dst := wanted[current]

		writeErr = writeAtomic(dst, func(f *os.File) error {
			_, err := f.Write(buf.Bytes())
			return err
		})
		if writeErr == nil {
			fmt.Printf("  %s\n", strings.TrimPrefix(dst, dir+string(filepath.Separator)))
			delete(wanted, current)
		}

		current = ""
	}

	walkErr := walkZipStream(src, func(name string) (io.Writer, bool) {
		flush()

		if writeErr != nil || len(wanted) == 0 {
			return nil, true
		}

		if _, ok := wanted[name]; !ok {
			return nil, false
		}

		current = name

		buf.Reset()

		return &buf, false
	})
	if walkErr == nil {
		flush()
	}

	switch {
	case writeErr != nil:
		return writeErr
	case len(wanted) == 0:
		return nil // a damaged tail does not matter once everything is there
	case walkErr != nil:
		return fmt.Errorf("%s: %w", a.URL, walkErr)
	default:
		return fmt.Errorf("%w: %d members missing in %s", errMemberMissing, len(wanted), a.URL)
	}
}

// openStream opens an archive for sequential reading. A value without a URL
// scheme is taken as a local file, for archives that were downloaded by hand.
func openStream(url string) (io.ReadCloser, error) {
	if !strings.Contains(url, "://") {
		f, err := os.Open(url)
		if err != nil {
			return nil, fmt.Errorf("open archive: %w", err)
		}

		return f, nil
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("User-Agent", userAgent)

	// No client timeout: it would also bound the body, and the archive takes
	// minutes to stream.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", url, err)
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("get %s: %s", url, resp.Status)
	}

	return resp.Body, nil
}

func mb(n int64) float64 {
	return float64(n) / (1 << 20)
}
