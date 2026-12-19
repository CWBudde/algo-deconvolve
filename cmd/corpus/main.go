// Command corpus fetches and checks the external audio material listed in
// testdata/sources.json.
//
// Nothing it downloads is committed. The files land in testdata/external/,
// and the manifest records the licence of every set (AGENTS.md rule 4). Large
// archives are not downloaded whole: single members are read with HTTP range
// requests.
//
//	go run ./cmd/corpus list                       # sets, licences, state
//	go run ./cmd/corpus fetch                      # all unrestricted sets
//	go run ./cmd/corpus fetch -set ears            # one set, also a restricted one
//	go run ./cmd/corpus verify                     # compare with external.sha256
//	go run ./cmd/corpus verify -update             # rewrite external.sha256
//	go run ./cmd/corpus check -dry d.wav -ir h.wav -wet y.wav
//	go run ./cmd/corpus render -dry d.wav -ir h.wav -out y.wav -snr 40
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	defaultManifest = "testdata/sources.json"
	defaultDir      = "testdata/external"
	defaultSums     = "testdata/external.sha256"
)

var (
	errUsage    = errors.New("usage: corpus list|fetch|verify|check|render [flags]")
	errUnknown  = errors.New("unknown set")
	errMismatch = errors.New("checksum mismatch")
)

func main() {
	err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "corpus:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errUsage
	}

	fl := flag.NewFlagSet(args[0], flag.ContinueOnError)
	manifestPath := fl.String("manifest", defaultManifest, "manifest file")
	dir := fl.String("dir", defaultDir, "directory for the downloaded files")

	switch args[0] {
	case "list":
		err := fl.Parse(args[1:])
		if err != nil {
			return err
		}

		return list(*manifestPath, *dir)
	case "fetch":
		only := fl.String("set", "", "fetch only this set")
		force := fl.Bool("force", false, "download again what is already there")

		err := fl.Parse(args[1:])
		if err != nil {
			return err
		}

		return fetch(*manifestPath, *dir, *only, *force)
	case "verify":
		sums := fl.String("sums", defaultSums, "checksum file")
		update := fl.Bool("update", false, "rewrite the checksum file")

		err := fl.Parse(args[1:])
		if err != nil {
			return err
		}

		return verify(*dir, *sums, *update)
	case "check":
		return checkCmd(fl, args[1:])
	case "render":
		return renderCmd(fl, args[1:])
	default:
		return errUsage
	}
}

func list(manifestPath, dir string) error {
	m, err := loadManifest(manifestPath)
	if err != nil {
		return err
	}

	for i := range m.Sets {
		s := &m.Sets[i]
		n, size := dirStats(filepath.Join(dir, s.Name))

		state := "free use with attribution"
		if s.Restricted != "" {
			state = "RESTRICTED: " + s.Restricted
		}

		fmt.Printf("%-10s %4d files %7.1f MB  %-14s %s\n", s.Name, n, mb(size), s.Licence, state)
		fmt.Printf("           %s\n           %s\n", s.Title, s.Record)
	}

	return nil
}

func dirStats(dir string) (files int, size int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // a missing set directory counts as empty
		}

		if info, ierr := d.Info(); ierr == nil {
			files++
			size += info.Size()
		}

		return nil
	})

	return files, size
}

func fetch(manifestPath, dir, only string, force bool) error {
	m, err := loadManifest(manifestPath)
	if err != nil {
		return err
	}

	found := false

	for i := range m.Sets {
		s := &m.Sets[i]

		switch {
		case only != "" && s.Name != only:
			continue
		case only == "" && s.Restricted != "":
			fmt.Printf("%s: skipped (%s); fetch it with -set %s\n", s.Name, s.Restricted, s.Name)
			continue
		}

		found = true

		fmt.Printf("%s: %s [%s]\n", s.Name, s.Title, s.Licence)

		for ai := range s.Archives {
			a := &s.Archives[ai]

			fmt.Printf(" %s\n", a.URL)

			err = fetchArchive(a, dir, force)
			if err != nil {
				return fmt.Errorf("%s: %w", s.Name, err)
			}
		}
	}

	if !found && only != "" {
		return fmt.Errorf("%w: %s", errUnknown, only)
	}

	return nil
}

// verify compares the downloaded files with the recorded checksums. Files of
// sets that were not fetched are reported as absent, not as errors, because
// restricted sets are optional.
func verify(dir, sumsPath string, update bool) error {
	have, err := hashTree(dir)
	if err != nil {
		return err
	}

	if update {
		return writeSums(sumsPath, have)
	}

	want, err := readSums(sumsPath)
	if err != nil {
		return err
	}

	bad, absent := 0, 0

	for path, sum := range want {
		got, ok := have[path]

		switch {
		case !ok:
			absent++
		case got != sum:
			bad++

			fmt.Printf("MISMATCH %s\n", path)
		}
	}

	for path := range have {
		if _, ok := want[path]; !ok {
			fmt.Printf("UNLISTED %s\n", path)
		}
	}

	fmt.Printf("%d listed, %d present and correct, %d absent, %d wrong\n",
		len(want), len(want)-absent-bad, absent, bad)

	if bad > 0 {
		return errMismatch
	}

	return nil
}

func hashTree(dir string) (map[string]string, error) {
	sums := make(map[string]string)

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || strings.HasSuffix(path, ".part") || strings.HasPrefix(d.Name(), ".") {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("open: %w", err)
		}
		defer func() { _ = f.Close() }()

		h := sha256.New()

		_, err = io.Copy(h, f)
		if err != nil {
			return fmt.Errorf("hash %s: %w", path, err)
		}

		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return fmt.Errorf("relative path: %w", err)
		}

		sums[filepath.ToSlash(rel)] = hex.EncodeToString(h.Sum(nil))

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", dir, err)
	}

	return sums, nil
}

func writeSums(path string, sums map[string]string) error {
	names := make([]string, 0, len(sums))
	for name := range sums {
		names = append(names, name)
	}

	sort.Strings(names)

	var sb strings.Builder
	for _, name := range names {
		fmt.Fprintf(&sb, "%s  %s\n", sums[name], name)
	}

	err := os.WriteFile(path, []byte(sb.String()), 0o644)
	if err != nil {
		return fmt.Errorf("write checksums: %w", err)
	}

	fmt.Printf("wrote %d checksums to %s\n", len(names), path)

	return nil
}

func readSums(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open checksums: %w", err)
	}
	defer func() { _ = f.Close() }()

	sums := make(map[string]string)

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if ok {
			sums[name] = sum
		}
	}

	err = sc.Err()
	if err != nil {
		return nil, fmt.Errorf("read checksums: %w", err)
	}

	return sums, nil
}
