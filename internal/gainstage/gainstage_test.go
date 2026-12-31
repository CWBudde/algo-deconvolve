package gainstage

import (
	"errors"
	"math"
	"math/rand"
	"testing"
)

func noise(n int) []float64 {
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // reproducible test signals

	x := make([]float64, n)
	for i := range x {
		x[i] = 0.1 * rng.NormFloat64()
	}

	return x
}

// TestApply checks what the two packages that use the stage rely on: the estimate
// gets the spectrum of each frame with its power, in order; the gain is √(1 − λ/P);
// no interference leaves the signal as it is.
func TestApply(t *testing.T) {
	t.Parallel()

	cfg, err := Options{MaxAttenuationDB: 60, NeighbourWeight: NoSmoothing, RiseSeconds: NoSmoothing, FrameSeconds: 0.064}.Resolve(16000)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.NFFT != 1024 || cfg.Hop != 256 || cfg.Gain.Bins != 513 || cfg.Amount != 1 {
		t.Fatalf("resolved to %+v", cfg)
	}

	x := noise(16000)

	transform, err := cfg.Transform()
	if err != nil {
		t.Fatal(err)
	}

	spectrum, err := transform.Forward(x)
	if err != nil {
		t.Fatal(err)
	}

	for _, share := range []float64{0, 0.75} {
		y, frame := append([]float64(nil), x...), 0

		err = cfg.Apply(y, func(late []float64, bins []complex128, power []float64) error {
			for k, b := range bins {
				if b != spectrum[frame][k] || math.Abs(power[k]-(real(b)*real(b)+imag(b)*imag(b))) > 1e-12*power[k] {
					t.Fatalf("frame %d, bin %d: %v with a power of %g", frame, k, b, power[k])
				}

				late[k] = share * power[k]
			}

			frame++

			return nil
		})
		if err != nil || frame != len(spectrum) {
			t.Fatalf("%d of %d frames: %v", frame, len(spectrum), err)
		}

		for i, v := range y {
			if want := x[i] * math.Sqrt(1-share); math.Abs(v-want) > 1e-12 {
				t.Fatalf("share %g: sample %d is %g, want %g", share, i, v, want)
			}
		}
	}

	failure := errors.New("no estimate")
	if err = cfg.Apply(x, func([]float64, []complex128, []float64) error { return failure }); !errors.Is(err, failure) {
		t.Errorf("the error of the estimate is lost: %v", err)
	}

	if cfg.Apply(x, nil) == nil {
		t.Error("no error without an estimate")
	}
}
