package bench

import (
	"math"
	"testing"

	algofft "github.com/cwbudde/algo-fft"
)

// TestMeasureSustain takes estimates apart whose parts are known, of sustained chords in
// a room, a hall and a tail. The last ones are what a method aims at that keeps the early
// part: the untouched source with a response whose late part is cut or fades. A cut within
// one of the parts that Sustain divides the reverberation into is the worst case, because
// the part has one gain: at 50 ms the source reads −0.2 to +0.5 dB instead of 0, and the
// late reverberation, of which there is none, 13 dB down and more. With one gain for the
// whole reverberation the source in the hall of 1.2 s read −9.9 dB.
func TestMeasureSustain(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"room-live_far-mono_snr40dB_sustained", "room-t60-1.2s_far-mono_snr40dB_sustained", "tail_t60-0.6s_drr+0dB_snr40dB_sustained",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := splitScenario(t, name)
			direct, fs := c.H.PreDelay[0], float64(c.SampleRate)

			// through returns a·s plus the reverberation with the gain of its
			// time in seconds after the direct sound, plus the noise.
			through := func(a, noise float64, gain func(at float64) float64) []float64 {
				taps := append([]float64(nil), c.H.Channels[0]...)
				for i := range taps {
					taps[i] *= gain(float64(i-direct) / fs)
				}

				taps[direct] = a
				out := make([]float64, len(c.Y[0]))

				err := algofft.ConvolveReal64(out, c.S, taps)
				if err != nil {
					t.Fatal(err)
				}

				for i, v := range c.Noise[0] {
					out[i] += noise * v
				}

				return out
			}
			all := func(b float64) func(float64) float64 { return func(float64) float64 { return b } }
			first := func(seconds float64) func(float64) float64 {
				return func(at float64) float64 {
					if at < seconds {
						return 1
					}

					return 0
				}
			}
			fading := func(at float64) float64 { return math.Exp(-math.Max(at, 0) / 0.2) }

			nothing, unread := math.Inf(-1), math.NaN()

			for _, tc := range []struct {
				name                        string
				estimate                    []float64
				loss, late, rest, tolerance float64
			}{
				{"the recording", c.Y[0], 0, 0, 0, 0.01},
				{"half the source", through(0.5, 1, all(1)), -6.02, 0, 0, 0.01},
				{"half the reverberation", through(1, 0.5, all(0.5)), 0, -6.02, -6.02, 0.01},
				{"half of all", through(0.5, 0.5, all(0.5)), -6.02, -6.02, -6.02, 0.01},
				{"twice the source, a tenth of the rest", through(2, 0.1, all(0.1)), 6.02, -20, -20, 0.02},
				{"nothing after 128 ms", through(1, 1, first(0.128)), 0, nothing, unread, 0.02},
				{"nothing after 50 ms", through(1, 1, first(0.05)), 0, nothing, unread, 0.6},
				{"a fading response", through(1, 1, fading), 0, unread, unread, 0.5},
				{"half the source, nothing after 50 ms", through(0.5, 1, first(0.05)), -6.02, nothing, unread, 1},
			} {
				got, err := MeasureSustain(c, tc.estimate)
				if err != nil {
					t.Fatal(err)
				}

				t.Logf("%-38s %+.2f", tc.name, got[0])

				// near is false for NaN, and unread wants nothing.
				near := func(got, want float64) bool {
					return math.IsNaN(want) || math.Abs(got-want) <= tc.tolerance
				}

				if !near(got[0].Loss, tc.loss) {
					t.Errorf("%s: a loss of %+.2f dB, want %+.2f", tc.name, got[0].Loss, tc.loss)
				}

				if tc.late == nothing && !(got[0].Late <= -12) || tc.late != nothing && !near(got[0].Late, tc.late) {
					t.Errorf("%s: late reverberation at %+.2f dB, want %+.2f", tc.name, got[0].Late, tc.late)
				}

				if !near(got[0].Rest, tc.rest) {
					t.Errorf("%s: the rest at %+.2f dB, want %+.2f", tc.name, got[0].Rest, tc.rest)
				}
			}
		})
	}
}

func TestMeasureSustainWithoutRoom(t *testing.T) {
	t.Parallel()

	s, err := Dry(DryConfig{Kind: DrySustained, SampleRate: 48000, Duration: 2, Rate: DrySustained.defaultRate(), Seed: 3})
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range [][]float64{{1}, {1, 0, 0, 0}, {0, 0, 1}} {
		direct := peakIndex(h, 0, len(h))

		c, err := Mix(s, &IR{SampleRate: 48000, Channels: [][]float64{h}, PreDelay: []int{direct}}, math.Inf(1), 1)
		if err != nil {
			t.Fatal(err)
		}

		got, err := MeasureSustain(c, c.Y[0], c.Y[0])
		if err != nil || len(got) != 2 || !(math.Abs(got[1].Loss) <= 1e-9) || !math.IsNaN(got[1].Late) || !math.IsNaN(got[1].Rest) {
			t.Errorf("the dry recording through %v: %+v, %v", h, got, err)
		}

		_, err = MeasureSustain(c, c.Y[0][1:])
		if err == nil {
			t.Error("no error for an estimate of another length")
		}

		_, err = MeasureSustain(c, make([]float64, len(c.Y[0])))
		if err == nil {
			t.Error("no error for a silent estimate")
		}
	}
}

// TestMeasureSustainWithoutSource reads an estimate that holds the reverberation only.
func TestMeasureSustainWithoutSource(t *testing.T) {
	t.Parallel()

	c := &Case{SampleRate: 48000, S: []float64{1}, Y: [][]float64{{1, 0.5}}, H: &IR{Channels: [][]float64{{1, 0.5}}, PreDelay: []int{0}}}

	got, err := MeasureSustain(c, []float64{0, 0.5})
	if err != nil || !math.IsInf(got[0].Loss, -1) || math.Abs(got[0].Rest) > 1e-9 {
		t.Errorf("%+v, %v, want a loss of -Inf and the rest at 0 dB", got, err)
	}
}

func TestMeasureSustainErrors(t *testing.T) {
	t.Parallel()

	response := func(direct int, taps ...float64) *IR {
		return &IR{Channels: [][]float64{taps}, PreDelay: []int{direct}}
	}
	s, y := []float64{1, 2}, [][]float64{{1, 2.5, 1}}

	for name, c := range map[string]*Case{
		"nil":                     nil,
		"no source":               {SampleRate: 48000, Y: y, H: response(0, 1, 0.5)},
		"no recording":            {SampleRate: 48000, S: s, H: response(0, 1, 0.5)},
		"an empty recording":      {SampleRate: 48000, S: s, Y: [][]float64{{}}, H: response(0, 1, 0.5)},
		"no sample rate":          {S: s, Y: y, H: response(0, 1, 0.5)},
		"no response":             {SampleRate: 48000, S: s, Y: y},
		"no pre-delay":            {SampleRate: 48000, S: s, Y: y, H: &IR{Channels: [][]float64{{1, 0.5}}}},
		"a negative pre-delay":    {SampleRate: 48000, S: s, Y: y, H: response(-1, 1, 0.5)},
		"a pre-delay past it":     {SampleRate: 48000, S: s, Y: y, H: response(2, 1, 0.5)},
		"a recording cut short":   {SampleRate: 48000, S: s, Y: [][]float64{{1, 2.5}}, H: response(0, 1, 0.5)},
		"a recording with a tail": {SampleRate: 48000, S: s, Y: [][]float64{{1, 2.5, 1, 0}}, H: response(0, 1, 0.5)},
		"a silent source":         {SampleRate: 48000, S: []float64{0, 0}, Y: y, H: response(0, 1, 0.5)},
	} {
		_, err := MeasureSustain(c, []float64{1, 2.5, 1})
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
