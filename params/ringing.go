package params

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-dsp/dsp/stft"
	"github.com/cwbudde/algo-linalg"
)

const (
	// modeFallDB is the fall in dB over which the values of one frequency are
	// followed for modeResidual. Over less, 10 dB, the frames that overlap make a
	// room as predictable as a string; over more, 20 dB, fewer falls end above the
	// noise.
	modeFallDB = 15.0
	// modeMinFrames and modeMaxFrames bound the length of such a fall. Two
	// modes have two coefficients, so a few frames more are needed; the upper
	// limit is 2.6 s at 48 kHz.
	modeMinFrames = 7
	modeMaxFrames = 121
	// modeMarginDB is how far above the noise of the recording (quietLevel) the
	// fall must end.
	modeMarginDB = 12.0

	// undershootFrames is the number of STFT frames over which the energy at one
	// frequency is averaged, 0.17 s at 48 kHz with the length of a frame, undershootDB how
	// far below the predicted reverberation it must lie to count, and
	// undershootAboveFloor how far above the noise floor the prediction must lie. It
	// must also lie less than decayRangeDB below the loudest moment of the same
	// frequency, so that the reading depends little on the SNR.
	// At one frequency the late response is a complex Gaussian noise. A single value lies
	// 9 dB below its mean in one of eight cases, the mean over the window rarely.
	undershootFrames     = 5
	undershootDB         = 9.0
	undershootAboveFloor = 10.0

	// maxResidualDB and minUndershoot are the limits of a source that rings: both must be
	// passed for an estimate to be refused. See "Strings" in the package comment.
	maxResidualDB = -15.0
	minUndershoot = 0.07

	// maxScatterOctaves is the largest standard deviation, over the octave bands and in
	// octaves, of the T60 of a room in which two bands or more have none.
	maxScatterOctaves = 0.55
)

// sourceRings reports whether every channel is that of a ringing source. It fills
// ModeResidual and Undershoot with the readings of the first channel that is not, or of
// the last one.
func (est *RoomEstimate) sourceRings(channels []channelEnergies, spectra []*spectrogram, ratio float64) (bool, error) {
	for c, s := range spectra {
		residual := s.modeResidual()

		share, err := s.undershoot(channels[c].t60, ratio)
		if err != nil {
			return false, err
		}

		est.ModeResidual, est.Undershoot = residual, share

		if !(residual < maxResidualDB && share > minUndershoot) {
			return false, nil
		}
	}

	return true, nil
}

// decaysAlike reports whether the T60 of a channel are those of one room although
// no band is read by both estimators: there is one in every octave band but one, or
// there is one in more than half of them and they differ over the bands by no more
// than maxScatterOctaves. A room decays in every
// band, and its T60 varies smoothly with the frequency (docs/research.md §1.2). In
// a long reverberation some low bands have no decay that is long enough to be
// read, but the others agree; the chance decays of a bowed string do not.
func decaysAlike(t60s []*FusedT60) bool {
	for _, e := range t60s {
		var octave []float64

		for _, b := range e.Bands {
			if b.Status == StatusOK {
				octave = append(octave, math.Log2(b.T60))
			}
		}

		if 2*len(octave) <= len(e.Bands) {
			continue
		}

		mean, square := 0.0, 0.0
		for _, v := range octave {
			mean += v / float64(len(octave))
		}

		for _, v := range octave {
			square += (v - mean) * (v - mean) / float64(len(octave))
		}

		if len(octave) >= len(e.Bands)-1 || math.Sqrt(square) <= maxScatterOctaves {
			return true
		}
	}

	return false
}

// spectrogram holds the STFT of a recording up to decayHighHz, with the frames of
// EstimateT60Distribution and a hop of a quarter frame.
type spectrogram struct {
	fs   float64
	nfft int
	// values and levels hold the values and the powers in dB by frame and bin.
	values [][]complex128
	levels [][]float64
	// cut marks the frames that hold digital silence, a hop or more of equal samples.
	cut []bool
	// loudest is the largest level, and quiet that of quietLevel.
	loudest, quiet float64
}

// newSpectrogram returns the STFT of x, without a frame if x is shorter than
// decaySpanFrames of them.
func newSpectrogram(x []float64, fs float64) (*spectrogram, error) {
	nfft := framesPerWindow
	for float64(nfft) < frameSeconds*fs {
		nfft *= 2
	}

	t, err := stft.New(nfft, nfft/framesPerWindow, stft.WithCenter(stft.PadNone))
	if err != nil {
		return nil, fmt.Errorf("params: spectrogram: %w", err)
	}

	s := &spectrogram{fs: fs, nfft: nfft, loudest: math.Inf(-1), quiet: math.Inf(-1)}

	frames := t.FrameCount(len(x))
	if frames < decaySpanFrames {
		return s, nil
	}

	spec := make([]complex128, t.Bins())
	bins := min(t.Bins()-1, int(decayHighHz*float64(nfft)/fs))
	s.values = make([][]complex128, frames)
	s.levels = make([][]float64, frames)
	s.cut = make([]bool, frames)
	step := nfft / framesPerWindow

	for m := range frames {
		for q := range framesPerWindow {
			part := x[(m+q)*step : (m+q+1)*step]
			s.cut[m] = s.cut[m] || slices.Min(part) == slices.Max(part)
		}

		err = t.FrameInto(spec, x, m)
		if err != nil {
			return nil, fmt.Errorf("params: spectrogram: %w", err)
		}

		s.values[m] = slices.Clone(spec[:bins+1])
		s.levels[m] = make([]float64, bins+1)

		for k, v := range s.values[m] {
			s.levels[m][k] = dB(power(v) + 1e-30)
			s.loudest = math.Max(s.loudest, s.levels[m][k])
		}
	}

	s.quiet, err = quietLevel(s.levels, s.hop())

	return s, err
}

// power returns |v|².
func power(v complex128) float64 { return real(v)*real(v) + imag(v)*imag(v) }

// hop returns the time in seconds between two frames.
func (s *spectrogram) hop() float64 { return float64(s.nfft/framesPerWindow) / s.fs }

// modeResidual returns how well two modes explain the decays at single
// frequencies: the median over the falls of what is left of the energy, in dB. It
// is NaN if there are fewer than minDecaySpans falls.
//
// A partial of a string is a pair of modes, one per direction of vibration, that
// differ slightly in frequency and decay (Weinreich 1977): it beats, so its
// level leaves the straight line that sourceDecays looks for, but the values
// of its bin still obey z[n] = a·z[n−1] + b·z[n−2]. In a room thousands of modes
// share a bin, and nothing predicts the next value but the overlap of the frames.
// A fall starts at every value that is a peak over the frequencies, at most
// decayRangeDB below the loudest one, and ends where the level lies
// modeFallDB lower.
func (s *spectrogram) modeResidual() float64 {
	var left []float64

	z := make([]complex128, 0, modeMaxFrames)

	for m := 0; m+modeMinFrames <= len(s.levels); m++ {
		for k := 1; k+1 < len(s.levels[m]); k++ {
			v := s.levels[m][k]
			if v < s.loudest-decayRangeDB || v < s.levels[m][k-1] || v < s.levels[m][k+1] || v-modeFallDB < s.quiet+modeMarginDB {
				continue
			}

			n := s.fallLength(m, k)
			if n == 0 {
				continue
			}

			z = z[:0]
			for i := m; i < m+n; i++ {
				z = append(z, s.values[i][k])
			}

			left = append(left, twoModeResidual(z))
		}
	}

	if len(left) < minDecaySpans {
		return math.NaN()
	}

	return median(left)
}

// fallLength returns the number of frames in which bin k falls by modeFallDB from
// frame m on, 0 if it does not: if it rises above its start first, holds its
// level at first, or takes too few or too many frames.
func (s *spectrogram) fallLength(m, k int) int {
	const (
		riseDB = 0.5
		knee   = 0.5
	)

	start := s.levels[m][k]

	for i := m + 1; i < min(len(s.levels), m+modeMaxFrames); i++ {
		v := s.levels[i][k]
		if v > start+riseDB {
			return 0
		}

		if v > start-modeFallDB {
			continue
		}

		n := i - m + 1
		if first := (start - s.levels[m+2][k]) / 2 * float64(n-1); n < modeMinFrames || first < knee*(start-v) {
			return 0
		}

		return n
	}

	return 0
}

// twoModeResidual fits z[n] = a·z[n−1] + b·z[n−2] to z by least squares and
// returns the energy of what is left over that of z in dB, 0 if no fit is
// possible. The mean slope of the level is taken out first, so that every frame
// counts alike. It does not change z.
func twoModeResidual(z []complex128) float64 {
	centre := float64(len(z)-1) / 2
	slope, norm := 0.0, 0.0

	for i, v := range z {
		t := float64(i) - centre
		slope += t * math.Log(power(v)+1e-300) / 2
		norm += t * t
	}

	slope /= norm

	y := make([]complex128, len(z))
	for i, v := range z {
		y[i] = v * complex(math.Exp(-slope*(float64(i)-centre)), 0)
	}

	// A single mode makes the two columns parallel, and one coefficient is enough.
	left, err := predictionResidual(y, 2)
	if errors.Is(err, linalg.ErrRankDeficient) {
		left, err = predictionResidual(y, 1)
	}

	if err != nil {
		return 0
	}

	return dB(math.Max(left, 1e-12))
}

// predictionResidual predicts every value of y from the third on from the order
// values before it, order being 1 or 2, with the coefficients that do so best, and
// returns the energy of the error over that of the values.
func predictionResidual(y []complex128, order int) (float64, error) {
	target := y[2:]
	before := make([]complex128, 0, order*len(target))

	for i := range target {
		for lag := 1; lag <= order; lag++ {
			before = append(before, y[i+2-lag])
		}
	}

	coeffs, err := linalg.SolveLeastSquaresComplex(before, len(target), order, target)
	if err != nil {
		return 0, err
	}

	left, total := 0.0, 0.0

	for i, v := range target {
		total += power(v)

		for j, c := range coeffs {
			v -= c * before[i*order+j]
		}

		left += power(v)
	}

	return left / total, nil
}

// undershoot returns the share of the time and the frequencies at which the
// energy lies more than undershootDB below the reverberation that a room of the
// given T60 in seconds per octave band and ratio (of energies) leaves there, of all
// at which that is audible. It is 0 if it is audible nowhere.
//
// The prediction is that of restCount per bin instead of per octave band. In
// a room nothing falls faster than the reverberation, at any frequency. An
// instrument has no common decay: its higher partials fall faster than the
// lower ones, a stopped string falls at once while others ring on, and between the
// partials the noise of the attack is gone at once. An octave band hides
// that behind its strongest partial. The lowest octave band is left out, whose
// few bins are not narrow against it, and so is digital silence, which is the
// work of an editor and says nothing about the room.
func (s *spectrogram) undershoot(t60 []float64, ratio float64) (float64, error) {
	if len(s.values) == 0 {
		return 0, nil
	}

	tracks := make([][]float64, len(s.values[0]))
	for k := range tracks {
		tracks[k] = make([]float64, len(s.values))
		for m := range s.values {
			tracks[k][m] = power(s.values[m][k])
		}
	}

	floors, err := noiseFloor(tracks, s.hop())
	if err != nil {
		return 0, err
	}

	all, below := 0, 0

	for b, o := range octaves(s.fs).Bands() {
		first := int(math.Ceil(o.LowCutoff * float64(s.nfft) / s.fs))
		last := min(len(tracks), int(math.Ceil(o.HighCutoff*float64(s.nfft)/s.fs)))

		if b == 0 || first >= last {
			continue
		}

		// A partial that rings on through the recording reads as noise in its own
		// bin; most bins of a band hold none.
		sorted := slices.Clone(floors[first:last])
		slices.Sort(sorted)
		floor := sorted[len(sorted)/4]

		for _, p := range tracks[first:last] {
			there := sums(p, undershootFrames)
			if len(there) == 0 {
				continue
			}

			predicted := sums(predictReverberation(p, floor, t60[b], ratio, s.hop()), undershootFrames)
			audible := math.Max(undershootAboveFloor*undershootFrames*floor, slices.Max(there)*math.Pow(10, -decayRangeDB/10))

			for i, sum := range there {
				if !(predicted[i] > audible) || slices.Contains(s.cut[i:i+undershootFrames], true) {
					continue
				}

				all++

				if sum < predicted[i]*math.Pow(10, -undershootDB/10) {
					below++
				}
			}
		}
	}

	if all == 0 {
		return 0, nil
	}

	return float64(below) / float64(all), nil
}
