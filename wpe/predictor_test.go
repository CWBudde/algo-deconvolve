package wpe

import (
	"errors"
	"math"
	"math/cmplx"
	"math/rand"
	"testing"

	"github.com/cwbudde/algo-deconvolve/internal/gainstage"
	"github.com/cwbudde/algo-dsp/dsp/window"
	"github.com/cwbudde/algo-linalg"
)

// frameCorrelations returns the correlation of white noise between two frames of
// one bin that are 0 to 4 hops apart: the correlation of the window with itself.
// The phase that the shift adds is the same for all frames of a bin and drops out
// of every prediction.
func frameCorrelations() [gainstage.Overlap + 1]float64 {
	const nfft = 1024

	var rho [gainstage.Overlap + 1]float64

	w := window.Generate(window.TypeHann, nfft, window.WithPeriodic())

	for lag := range rho {
		for i := lag * nfft / gainstage.Overlap; i < nfft; i++ {
			rho[lag] += w[i] * w[i-lag*nfft/gainstage.Overlap]
		}
	}

	for lag := len(rho) - 1; lag >= 0; lag-- {
		rho[lag] /= rho[0]
	}

	return rho
}

// noiseShares returns the power of the prediction that a filter of taps
// coefficients makes of white noise without a room, as a share of the power of the
// noise: shared is what it reads from the samples that a frame shares with those
// before it, with all the data in the world, and scatter, over the number of
// frames, what comes on top because the coefficients are fitted to the recording
// itself.
//
// With ρ the correlation of the frames, R_ij = ρ(i−j), r_i = ρ(D+i) and
// A = (R + loading·I)⁻¹, the coefficients are g = A·r and shared is gᵀRg. The
// estimate of r from N frames scatters by C/N with C_ij = Σ_m ρ(m)·ρ(m+i−j)
// (Bartlett 1946), and scatter is tr(A·R·A·C).
func noiseShares(t *testing.T, delay, taps int, loading float64) (shared, scatter float64) {
	t.Helper()

	table := frameCorrelations()
	rho := func(lag int) float64 {
		lag = max(lag, -lag)
		if lag >= len(table) {
			return 0
		}

		return table[lag]
	}

	n := taps
	r, g := make([]float64, n), make([]float64, n)
	matrix, loaded, spread := make([]float64, n*n), make([]float64, n*n), make([]float64, n*n)

	for i := range n {
		r[i] = rho(delay + i)
		g[i] = r[i]

		for j := range n {
			matrix[i*n+j] = rho(i - j)
			loaded[i*n+j] = rho(i - j)

			for m := -gainstage.Overlap; m <= gainstage.Overlap; m++ {
				spread[i*n+j] += rho(m) * rho(m+i-j)
			}
		}
	}

	inverse := append([]float64(nil), matrix...) // A·R

	err := errors.Join(linalg.AddDiagonal(loaded, n, loading), linalg.Cholesky(loaded, n))
	if err == nil {
		err = errors.Join(linalg.CholeskySolve(loaded, n, g, 1), linalg.CholeskySolve(loaded, n, spread, n),
			linalg.CholeskySolve(loaded, n, inverse, n))
	}

	if err != nil {
		t.Fatal(err)
	}

	for i := range n {
		for j := range n {
			shared += g[i] * matrix[i*n+j] * g[j]
			scatter += inverse[i*n+j] * spread[j*n+i]
		}
	}

	return shared, scatter
}

// TestDelay derives the default delay from the window: with three hops an ideal
// predictor reads 0.02 % of white noise from the samples that the frames share,
// with two it reads 9.0 %, and with one 73 %. From four hops, a
// whole frame, no sample is shared. 150 coefficients stand for a filter without an
// end; the default filter comes to 71 % and 8.4 % for one hop and two.
func TestDelay(t *testing.T) {
	t.Parallel()

	cfg, err := Options{}.resolve(48000)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.delay != defaultDelay || cfg.Hop*gainstage.Overlap != cfg.NFFT {
		t.Fatalf("a delay of %d hops of %d samples for a frame of %d", cfg.delay, cfg.Hop, cfg.NFFT)
	}

	for _, tc := range []struct {
		delay     int
		low, high float64
	}{{1, 0.72, 0.74}, {2, 0.088, 0.091}, {defaultDelay, 1e-4, 2.5e-4}, {4, 0, 1e-20}} {
		shared, _ := noiseShares(t, tc.delay, 150, minLoading)
		t.Logf("delay of %d hops: %.5f of white noise from shared samples", tc.delay, shared)

		if shared < tc.low || shared > tc.high {
			t.Errorf("delay of %d hops: a share of %g, want %g to %g", tc.delay, shared, tc.low, tc.high)
		}
	}
}

// TestLoading solves the equations of a bin without power, whose coefficients are
// 0, and of a pure tone, whose matrix has the rank 1: K coefficients then predict
// the share K/(K+loading) of its amplitude, whatever its frequency. Without the loading the tone is an
// error of linalg.CholeskyComplex.
func TestLoading(t *testing.T) {
	t.Parallel()

	const (
		taps, frames = 20, 400
		loading      = 0.5
	)

	fill := func() (*normal, *past, []complex128) {
		before, equations := newPast(2, 3, taps), newNormal(2, taps)

		// The frames before the first one are part of the tone here, so that the
		// matrix is that of an endless one.
		tone := func(i int) []complex128 { return []complex128{0, cmplx.Exp(complex(0, 0.7*float64(i)))} }
		for i := range before.span {
			before.push(tone(i - before.span))
		}

		for i := range frames {
			equations.add(tone(i), before)
			before.push(tone(i))
		}

		// Of a tone every diagonal holds one value, that of the first column,
		// whose conjugate add leaves in the first row.
		for k := range 2 {
			matrix := equations.matrix[k*taps*taps : (k+1)*taps*taps]
			column := append([]complex128(nil), matrix[:taps]...)

			for i := range taps {
				for j := range i + 1 {
					matrix[i*taps+j] = cmplx.Conj(column[i-j])
				}
			}
		}

		return equations, before, tone(frames)
	}

	equations, before, next := fill()

	g, err := equations.solve(loading)
	if err != nil {
		t.Fatal(err)
	}

	power := make([]float64, 2)
	predict(power, g, before)

	amplitude := cmplx.Abs(next[1]) * taps / (taps + loading)

	want := amplitude * amplitude
	if power[0] != 0 || math.Abs(power[1]-want) > 1e-9 {
		t.Errorf("predicted powers %v, want 0 and %g", power, want)
	}

	for _, v := range g[:taps] {
		if v != 0 {
			t.Fatalf("a bin without power has the coefficients %v", g[:taps])
		}
	}

	equations, _, _ = fill()

	_, err = equations.solve(0)
	if !errors.Is(err, linalg.ErrNotPositiveDefinite) {
		t.Errorf("a tone without loading: %v", err)
	}
}

// TestNormalEquations compares the equations with the sums they stand for,
// written out.
func TestNormalEquations(t *testing.T) {
	t.Parallel()

	const (
		bins, frames = 3, 40
		tolerance    = 1e-12
	)

	rng := rand.New(rand.NewSource(1)) //nolint:gosec // reproducible test signals
	spectrum := make([][]complex128, frames)

	for i := range spectrum {
		for range bins {
			spectrum[i] = append(spectrum[i], complex(rng.NormFloat64(), rng.NormFloat64()))
		}
	}

	at := func(frame, bin int) complex128 {
		if frame < 0 {
			return 0
		}

		return spectrum[frame][bin]
	}

	for _, size := range [][2]int{{1, 1}, {3, 5}, {4, 1}, {4, 30}, {2, 60}} {
		delay, taps := size[0], size[1]
		before, equations := newPast(bins, delay, taps), newNormal(bins, taps)

		for i, frame := range spectrum {
			if i > 0 {
				before.push(spectrum[i-1])
			}

			equations.add(frame, before)
		}

		equations.complete(before)

		for k := range bins {
			for i := range taps {
				right := complex(0, 0)
				for l := range frames {
					right += at(l-delay-i, k) * cmplx.Conj(at(l, k))
				}

				if cmplx.Abs(right-equations.right[k*taps+i]) > tolerance*frames {
					t.Fatalf("D %d, K %d, bin %d: r_%d is %v, want %v", delay, taps, k, i, equations.right[k*taps+i], right)
				}

				for j := range i + 1 {
					want := complex(0, 0)
					for l := range frames {
						want += at(l-delay-i, k) * cmplx.Conj(at(l-delay-j, k))
					}

					if got := equations.matrix[(k*taps+i)*taps+j]; cmplx.Abs(got-want) > tolerance*frames {
						t.Fatalf("D %d, K %d, bin %d: R_%d,%d is %v, want %v", delay, taps, k, i, j, got, want)
					}
				}
			}
		}
	}
}
