package wpe

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"testing"
)

// withoutModelHashes holds, per platform, the SHA-256 of what TestSubtractWithoutModel makes,
// as computed on d63b50c, the commit before the source model. The last bits differ between
// platforms and with the race detector, so it is pinned only where it was measured.
var withoutModelHashes = map[string]string{
	"darwin/arm64": "12bf1ea1c9da368b747b37a5a963a9a5d1ccd961b53be3d7543953baa212bf6b",
}

// TestSubtractWithoutModel checks that without SubtractOptions.Components the output is bit
// for bit that of the commit before the source model.
func TestSubtractWithoutModel(t *testing.T) {
	t.Parallel()

	hash := sha256.New()

	for channels := 1; channels <= 3; channels++ {
		x := noisy(testRecording(t, channels), 1e-4)

		for _, o := range []SubtractOptions{
			{},
			quickOptions, quickOptions.shaped(0), quickOptions.shaped(0.5), quickOptions.shaped(1), quickOptions.shaped(2),
			{FrameSeconds: 0.032, FilterSeconds: 0.08, LowFilterSeconds: 0.03, Iterations: 3, Loading: 1e-3},
		} {
			for _, y := range subtract(t, x, o) {
				bits := make([]byte, 0, 8*len(y))
				for _, v := range y {
					bits = binary.LittleEndian.AppendUint64(bits, math.Float64bits(v))
				}

				hash.Write(bits)
			}
		}
	}

	platform, got := runtime.GOOS+"/"+runtime.GOARCH, fmt.Sprintf("%x", hash.Sum(nil))
	t.Logf("SHA-256 on %s: %s", platform, got)

	want, ok := withoutModelHashes[platform]
	if !ok || raceDetector {
		t.Skipf("no hash on record for %s, race detector %t", platform, raceDetector)
	}

	if got != want {
		t.Errorf("the output without a model changed: SHA-256 %s, before the model %s", got, want)
	}
}
