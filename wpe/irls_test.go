package wpe

import (
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
	"testing"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
)

// TestWeightedNormalEquations compares the weighted equations of two bands with the sums
// they stand for, written out, for 1 to 3 channels and for frames that are added in
// batches of different size.
func TestWeightedNormalEquations(t *testing.T) {
	t.Parallel()

	const (
		bins, frames, delay = 5, 45, 3
		tolerance           = 1e-12
	)

	for channels := 1; channels <= 3; channels++ {
		rng := rand.New(rand.NewSource(int64(channels))) //nolint:gosec // reproducible test signals
		spectrum, weights := make([][]complex128, frames), make([][]float64, frames)

		for i := range spectrum {
			for range channels * bins {
				spectrum[i] = append(spectrum[i], complex(rng.NormFloat64(), rng.NormFloat64()))
			}

			for range bins {
				weights[i] = append(weights[i], rng.ExpFloat64())
			}
		}

		at := func(frame, channel, bin int) complex128 {
			if frame < 0 {
				return 0
			}

			return spectrum[frame][channel*bins+bin]
		}

		for _, size := range []int{1, 7, batch} {
			for _, b := range []band{{0, 2, 4}, {2, bins, 6}} {
				history, equations := newHistory(channels*bins, delay, 6, batch), newNormals(b.to-b.from, channels*b.taps, channels)

				for i, frame := range spectrum {
					history.push(frame)

					if count := i%size + 1; count == size || i == frames-1 {
						equations.addWeighted(history, weights[i+1-count:i+1], b.from)
					}
				}

				order := channels * b.taps
				u := func(l, i, bin int) complex128 { return at(l-delay-i%b.taps, i/b.taps, bin) }

				for k := b.from; k < b.to; k++ {
					for i := range order {
						for c := range channels {
							want := complex(0, 0)
							for l := range frames {
								want += complex(weights[l][k], 0) * u(l, i, k) * cmplx.Conj(at(l, c, k))
							}

							if got := equations.right[((k-b.from)*order+i)*channels+c]; cmplx.Abs(got-want) > tolerance*frames {
								t.Fatalf("%d channels, bin %d: r_%d of channel %d is %v, want %v", channels, k, i, c, got, want)
							}
						}

						for j := range i + 1 {
							want := complex(0, 0)
							for l := range frames {
								want += complex(weights[l][k], 0) * u(l, i, k) * cmplx.Conj(u(l, j, k))
							}

							if got := equations.matrix[((k-b.from)*order+i)*order+j]; cmplx.Abs(got-want) > tolerance*frames {
								t.Fatalf("%d channels, bin %d: R_%d,%d is %v, want %v", channels, k, i, j, got, want)
							}
						}
					}
				}
			}
		}
	}
}

// TestWeigh checks the weights against max(power, floor)^(shape/2 − 1), relative to
// the largest power of the bin.
func TestWeigh(t *testing.T) {
	t.Parallel()

	for _, shape := range []float64{0, 0.5, 1, 2} {
		powers := []float64{8, 2, 8e-10, 8e-12, 0}
		for i, want := range []float64{1, 0.25, 1e-10, 1e-10, 1e-10} {
			power := []float64{powers[i], 0, 1e-262}
			weigh(power, []float64{8, 0, 1e-260}, shape)

			want = math.Pow(want, shape/2-1)
			if math.Abs(power[0]/want-1) > 1e-12 || power[1] != 1 || power[2] != 1 {
				t.Errorf("shape %g: the power %g has the weight %g, want %g; without power %g, want 1", shape, powers[i], power[0], want, power[1:])
			}
		}
	}
}

// weightedShare returns the power of the prediction that Subtract makes of white noise
// without a room, as a share of the power of the noise.
func weightedShare(t *testing.T, seconds float64, channels int, o SubtractOptions) float64 {
	t.Helper()

	s, err := o.resolve(testRate, channels)
	if err != nil {
		t.Fatal(err)
	}

	total, predicted := 0.0, 0.0
	x := make([][]float64, channels)

	for c := range x {
		x[c] = bursts(seconds, int64(31+c), [2]float64{0, seconds})
	}

	transform, err := gainstage.Config{NFFT: s.nfft, Hop: s.hop}.Transform()
	if err != nil {
		t.Fatal(err)
	}

	if !s.limit(transform.FrameCount(len(x[0]))) {
		t.Fatal("too short")
	}

	read := s.frames(x, transform)

	f, err := s.estimate(read)
	if err != nil {
		t.Fatal(err)
	}

	before, late := s.past(), make([]complex128, s.channels*s.bins)

	err = read(func(frame []complex128) error {
		f.predict(late, before)
		before.push(frame)

		total, predicted = total+framePower(frame), predicted+framePower(late)

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return predicted / total
}

// TestWeightedWhiteNoise measures the share of white noise without a room that is
// predicted, for the shapes, one and two channels and delays of two and three hops, in
// 10 s with 20 coefficients per channel and frames of 16 ms.
//
// Without weights, shape 2, the share is the one that noiseShares works out for one
// channel. Weights take less from the samples that the frames share: they favour the
// quiet frames, and those have little to be found in their neighbours. Of one channel shape 0
// predicts 1.8 % at two hops, not 9 %. Two channels undo that, with 8.5 % after three
// iterations, so the delay of three hops is needed with weights as well, and is enough:
// four predict the same to a twentieth.
func TestWeightedWhiteNoise(t *testing.T) {
	t.Parallel()

	const seconds, taps = 10, 20

	for _, tc := range []struct {
		shape      float64
		iterations int
		// want holds the shares measured at a delay of 2, 3 and 4 hops, by channels.
		want [2][3]float64
	}{
		{0, 1, [2][3]float64{{0.0044, 0.0013, 0.0013}, {0.0342, 0.0086, 0.0085}}},
		{0, 3, [2][3]float64{{0.0184, 0.0062, 0.0062}, {0.0852, 0.0241, 0.0239}}},
		{0.5, 1, [2][3]float64{{0.0112, 0.0017, 0.0016}, {0.0458, 0.0093, 0.0092}}},
		{1, 1, [2][3]float64{{0.0276, 0.0029, 0.0028}, {0.0612, 0.0110, 0.0108}}},
		{1, 3, [2][3]float64{{0.0751, 0.0084, 0.0081}, {0.0996, 0.0187, 0.0184}}},
		{2, 1, [2][3]float64{{0.0937, 0.0088, 0.0084}, {0.1015, 0.0174, 0.0171}}},
	} {
		for channels := 1; channels <= 2; channels++ {
			t.Run(fmt.Sprintf("shape %g, %d iterations, %d channels", tc.shape, tc.iterations, channels), func(t *testing.T) {
				t.Parallel()

				var got [3]float64

				for i := range got {
					o := SubtractOptions{
						FrameSeconds: 0.016, DelaySeconds: float64(2+i) * 0.004, FilterSeconds: taps * 0.004,
						Loading: minLoading, Iterations: tc.iterations,
					}
					got[i] = weightedShare(t, seconds, channels, o.shaped(tc.shape))

					if want := tc.want[channels-1][i]; math.Abs(got[i]/want-1) > 0.1 {
						t.Errorf("delay %d: %.4f of the noise is predicted, measured %.4f", 2+i, got[i], want)
					}

					if tc.shape == 2 && channels == 1 {
						shared, scatter := noiseShares(t, 2+i, taps, minLoading)
						if want := shared + scatter/(seconds/0.004); math.Abs(got[i]/want-1) > 0.1 {
							t.Errorf("delay %d: %.4f of the noise is predicted, expected %.4f", 2+i, got[i], want)
						}
					}
				}

				t.Logf("%.4f of the noise is predicted", got)
			})
		}
	}
}
