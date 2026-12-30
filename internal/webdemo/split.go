package webdemo

import (
	"fmt"
	"math"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/params"
)

// Output is a split recording and what the page says about it.
type Output struct {
	// Split is what deconvolve.Split returned, unchanged. Its impulse responses
	// follow definition A of docs/research.md §3: the direct path of channel 0
	// is exactly 1.0 at PreDelay[0].
	Split *deconvolve.Result
	// Summary holds the numbers of the page.
	Summary Summary
}

// Summary holds the numbers that the page shows.
type Summary struct {
	// Status is the status of the room estimate: "ok", or why there is none.
	Status string
	// Found says whether there is a room estimate (params.StatusOK).
	Found bool
	// DRR is deconvolve.Result.DRR, the direct-to-reverberant ratio in dB of the
	// impulse response. It is +Inf without a room.
	DRR float64
	// Bands holds one entry per octave band, low to high.
	Bands []Band
}

// Band is the reverberation time in one octave band.
type Band struct {
	// Hz is the nominal centre frequency: 63, 125, 250 and so on.
	Hz int
	// T60 is the estimated reverberation time in seconds per channel, NaN where
	// there is none. Without a room estimate a band can still have one, of
	// decays that are not those of a room.
	T60 []float64
	// Status says per channel why there is no T60, or "ok".
	Status []string
}

// Split splits a recording with deconvolve.Split and its default options. It
// takes any recording that deconvolve.Split takes, returns its errors and does
// not change rec.
func Split(rec Recording) (*Output, error) {
	res, err := deconvolve.Split(rec.Channels, rec.SampleRate, deconvolve.Options{})
	if err != nil {
		return nil, fmt.Errorf("webdemo: %w", err)
	}

	return &Output{Split: res, Summary: summarise(res)}, nil
}

// summarise returns the numbers of the page for res.
func summarise(res *deconvolve.Result) Summary {
	s := Summary{
		Status: res.Room.Status.String(),
		Found:  res.Room.Status == params.StatusOK,
		DRR:    res.DRR,
	}

	for c, channel := range res.Room.T60 {
		for i, b := range channel.Bands {
			if c == 0 {
				s.Bands = append(s.Bands, Band{Hz: nominal(b.CenterFreq)})
			}

			s.Bands[i].T60 = append(s.Bands[i].T60, b.T60)
			s.Bands[i].Status = append(s.Bands[i].Status, b.Status.String())
		}
	}

	return s
}

// nominal returns the name in Hz of the octave band with the exact centre
// frequency f (IEC 61260, base 10): 63 for 63.1 Hz, 4000 for 3981 Hz.
func nominal(f float64) int {
	return int(math.Round(1000 * math.Exp2(math.Round(math.Log2(f/1000)))))
}
