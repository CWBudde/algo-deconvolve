package joint

import (
	"testing"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
)

// testStage returns the default gain stage at testRate.
func testStage(t *testing.T) gainstage.Config {
	t.Helper()

	stage, err := gainstage.Options{}.Resolve(testRate)
	if err != nil {
		t.Fatal(err)
	}

	return stage
}
