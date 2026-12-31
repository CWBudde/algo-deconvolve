package wpe

import (
	"encoding/json"
	"math"
	"math/cmplx"
	"os"
	"testing"
)

// parity is testdata/nara_wpe.json: a spectrogram and what NARA-WPE makes of it. The
// arrays are bin, channel, frame, and real and imaginary part.
type parity struct {
	Delay, Taps int
	Input       [][][][2]float64
	Cases       []struct {
		Channels, Iterations int
		Shape                float64
		Output               [][][][2]float64
	}
}

// model returns the model of a case, all bins in one band.
func (p parity) model(channels, iterations int, shape, loading float64) model {
	return model{
		channels: channels, bins: len(p.Input), delay: p.Delay, bands: []band{{0, len(p.Input), p.Taps}},
		shape: shape, iterations: iterations, loading: loading,
	}
}

// distance runs the model on the input and returns the largest difference from want,
// relative to the largest value of the input.
func (p parity) distance(t *testing.T, m model, want [][][][2]float64) float64 {
	t.Helper()

	peak, worst, frames := 0.0, 0.0, len(p.Input[0][0])
	read := func(visit func([]complex128) error) error {
		for i := range frames {
			frame := make([]complex128, m.channels*m.bins)

			for k, bin := range p.Input {
				for c := range m.channels {
					frame[c*m.bins+k] = complex(bin[c][i][0], bin[c][i][1])
					peak = max(peak, cmplx.Abs(frame[c*m.bins+k]))
				}
			}

			err := visit(frame)
			if err != nil {
				return err
			}
		}

		return nil
	}

	f, err := m.estimate(read)
	if err != nil {
		t.Fatal(err)
	}

	before, late, at := m.past(), make([]complex128, m.channels*m.bins), 0

	err = read(func(frame []complex128) error {
		f.predict(late, before)
		before.push(frame)

		for k, bin := range want {
			for c := range m.channels {
				v := bin[c][at]
				d := cmplx.Abs(frame[c*m.bins+k] - late[c*m.bins+k] - complex(v[0], v[1]))

				// NaN is no distance: neither above a limit nor below one.
				if math.IsNaN(d) || math.IsInf(d, 0) {
					t.Fatalf("frame %d, bin %d, channel %d is %g", at, k, c, d)
				}

				worst = max(worst, d)
			}
		}

		at++

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return worst / peak
}

// TestParity compares Subtract, from spectrogram to spectrogram, with NARA-WPE 0.0.11
// (Drude et al. 2018), for one and two channels and both ends of the shape.
//
// The tolerances were derived before the first comparison, relative to the largest
// value of the input. testdata/make_fixture.py measures on NARA-WPE itself that a
// loading of the matrices by δ changes the output by at most 36·δ. Rounding in the sums
// over 80 frames is a change of the matrices by at most 80·2.2e-16 of an entry, times
// their order of 8: 5e-12 without loading. NARA-WPE loads nothing; the least loading
// that the options allow, 1e-9, may add 36e-9, and 5e-8 is the limit there.
//
// Measured: at most 1.1e-14 without loading and 3.6e-8 with 1e-9.
func TestParity(t *testing.T) {
	t.Parallel()

	const exact, loaded = 5e-12, 5e-8

	raw, err := os.ReadFile("testdata/nara_wpe.json")
	if err != nil {
		t.Fatal(err)
	}

	var p parity

	err = json.Unmarshal(raw, &p)
	if err != nil {
		t.Fatal(err)
	}

	if len(p.Cases) != 4 || len(p.Input) != 3 || p.Delay == defaultDelay {
		t.Fatalf("%d cases of %d bins with a delay of %d", len(p.Cases), len(p.Input), p.Delay)
	}

	for _, c := range p.Cases {
		without := p.distance(t, p.model(c.Channels, c.Iterations, c.Shape, 0), c.Output)
		with := p.distance(t, p.model(c.Channels, c.Iterations, c.Shape, minLoading), c.Output)
		t.Logf("%d channels, shape %g, %d iterations: %.1e, with a loading of 1e-9 %.1e", c.Channels, c.Shape, c.Iterations, without, with)

		if without > exact || with > loaded {
			t.Errorf("%d channels, shape %g: %g and %g from NARA-WPE", c.Channels, c.Shape, without, with)
		}

		// The fixture tells these apart.
		late, short, few, other := p.model(c.Channels, c.Iterations, c.Shape, 0), p.model(c.Channels, c.Iterations, c.Shape, 0),
			p.model(c.Channels, c.Iterations-1, c.Shape, 0), p.model(c.Channels, c.Iterations, c.Shape+0.01, 0)
		late.delay++
		short.bands[0].taps--

		for name, m := range map[string]model{"delay": late, "filter": short, "iterations": few, "shape": other} {
			if d := p.distance(t, m, c.Output); d < 1e4*loaded {
				t.Errorf("%d channels, shape %g: another %s is only %g away", c.Channels, c.Shape, name, d)
			}
		}
	}
}
