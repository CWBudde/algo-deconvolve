package bench

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"runtime"
	"testing"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

// baselineTableHashes holds, per platform, the SHA-256 of the JSON of the
// rows of TrivialSplit and OracleSource in baselineRows, as computed on the
// base of docs/decisions.md item 2.4 (before metrics.Measure existed). The refactoring of
// Score onto Measure must leave every value of those rows bit for bit as it
// was. The rendering of the truth and the arithmetic of the analysis differ
// in their last bits between platforms, so the hash is pinned only where it
// was measured.
var baselineTableHashes = map[string]string{
	"darwin/arm64": "3f02992e30d0563bf2df77619f780eeda56f4a492d5048a07251d990302afda9",
}

// TestBaselineTableHash checks that the rows of the two baselines of
// docs/decisions.md item 1.3 (a) and (c) on Grid are bit for bit those of the base.
func TestBaselineTableHash(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("renders and scores the whole grid")
	}

	b := baselineRows(t)

	var rows []metrics.Row

	for _, r := range b.Table.Rows {
		if r.Estimator == (TrivialSplit{}).Name() || r.Estimator == (OracleSource{}).Name() {
			rows = append(rows, r)
		}
	}

	var buf bytes.Buffer

	err := (&metrics.Table{Rows: rows}).WriteJSON(&buf)
	if err != nil {
		t.Fatal(err)
	}

	platform := runtime.GOOS + "/" + runtime.GOARCH
	got := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	t.Logf("%d rows, SHA-256 of their JSON on %s: %s", len(rows), platform, got)

	want, ok := baselineTableHashes[platform]
	if !ok {
		t.Skipf("no hash of the base on record for %s", platform)
	}

	if got != want {
		t.Errorf("the rows of the two baselines changed: SHA-256 %s, the base has %s", got, want)
	}
}
