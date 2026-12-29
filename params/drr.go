package params

import (
	"fmt"
	"math"
	"slices"

	"github.com/cwbudde/algo-deconvolve/metrics"
	mir "github.com/cwbudde/algo-dsp/measure/ir"
	algofft "github.com/cwbudde/algo-fft"
)

const (
	// curveClip bounds the cost by which one event can speak against a
	// ratio.
	curveClip = 25.0
	// curveTemper scales the summed cost of the events before it is read as
	// a likelihood: the frames of an event and the events of one response
	// are not independent.
	curveTemper = 0.3

	// ratioPriorDB is the standard deviation in dB, around 0 dB, of the
	// ratio in one band before anything is heard: rooms and mixes lie
	// between about −15 and +15 dB. It matters only where the recording says
	// little.
	ratioPriorDB = 8.0
	// ratioBandDB is the scatter in dB of the ratio of an octave band around
	// the common level of all bands, after the T60 of the band is accounted
	// for, and ratioTopDB that of what lies above the octave bands, where a
	// response often ends.
	ratioBandDB = 2.0
	ratioTopDB  = 10.0

	// commonRangeDB and commonStepDB are the grid of the common level.
	commonRangeDB = 25.0
	commonStepDB  = 0.5
)

// fillDRR estimates the band, the DRR, the gap and the delay between the
// channels from the prepared channels y (prepare) and their T60.
// The coherence is nil for one channel. Two channels that are the same but for
// a level and a delay are read as one: their coherence would say that nothing
// reverberates, while they hold a mono recording. If they are no copies
// (twoMicrophones) the coherence is right, and the estimate is taken back. spectra
// holds the STFT of the channels whose coherence does not prove a reverberation.
func (est *RoomEstimate) fillDRR(y [][]float64, t60s []*FusedT60, co *coherence, spectra []*spectrogram) error {
	fs := float64(est.SampleRate)
	edges := bandEdges(fs)

	dry := false

	if co != nil && co.median() > equalCoherence {
		var err error

		dry, err = co.twoMicrophones(y[0], y[1], fs)
		if err != nil {
			return err
		}

		y, spectra = y[:1], spectra[:1]
	}

	t60, ok := commonT60(t60s)
	if !ok {
		est.Status = StatusNoDecay

		return nil
	}

	var onsets [][]int

	evidence := newBandEvidence(edges, t60)
	heard := 0
	channels := make([]channelEnergies, len(y))

	for c, x := range y {
		own, ok := fillMissing(t60s[c].T60s())
		if !ok {
			own = t60
		}

		energies, err := frameEnergies(x, fs, edges)
		if err != nil {
			return err
		}

		floors, err := noiseFloor(energies, frameTime(fs))
		if err != nil {
			return err
		}

		at, err := onsetFrames(x, fs)
		if err != nil {
			return err
		}

		onsets = append(onsets, at)
		channels[c] = channelEnergies{p: energies, floors: floors, t60: own}

		heard += evidence.addEvents(channelCurves(energies, floors, edges, at, own, frameTime(fs)), len(y))
	}

	if heard == 0 {
		est.Status = StatusNoDecay

		return nil
	}

	if len(y) == 2 {
		evidence.addCoherence(co)
	}

	ratios, spread := evidence.ratios()

	err := est.reading(y, evidence, ratios, spread)
	if err != nil {
		return err
	}

	if est.Status != StatusOK {
		return nil
	}

	stands, err := est.confirm(t60s[:len(y)], channels, spectra, dry)
	if err != nil || !stands {
		return err
	}

	if co != nil {
		est.ChannelDelay = co.delay()
	}

	est.Gap, est.GapHeard, err = estimateGap(y[0], fs, onsets[0], est)

	return err
}

// commonT60 returns the T60 of every octave band, the geometric mean over the
// channels, with gaps filled from the neighbours.
func commonT60(t60s []*FusedT60) ([]float64, bool) {
	var sum []float64

	count := 0.0

	for _, e := range t60s {
		t60, ok := fillMissing(e.T60s())
		if !ok {
			continue
		}

		if sum == nil {
			sum = make([]float64, len(t60))
		}

		for i, v := range t60 {
			sum[i] += math.Log(v)
		}

		count++
	}

	for i := range sum {
		sum[i] = math.Exp(sum[i] / count)
	}

	return sum, count > 0
}

// onsetFrames returns the onsets of x in frames of the event model.
func onsetFrames(x []float64, fs float64) ([]int, error) {
	nfft := 64
	for float64(nfft) < 0.04*fs {
		nfft *= 2
	}

	times, err := detectOnsets(x, fs, nfft, nfft/4)
	if err != nil {
		return nil, err
	}

	out := make([]int, len(times))
	for i, t := range times {
		out[i] = int(t * fs / float64(frameSamples(fs)))
	}

	return out, nil
}

// bandEvidence collects what the recording says about the ratio of direct
// over reverberant energy, in dB, per band.
type bandEvidence struct {
	edges []float64
	// offset is what the T60 of a band adds to its ratio relative to a
	// decay of 1 s: at the same level at its start (the white start of
	// docs/research.md §1.2) a longer decay holds more energy.
	offset []float64
	// cost is minus twice the log likelihood.
	cost []curve
	// octaves is the number of octave bands; the band after them, if any,
	// is loosely tied to the others.
	octaves int
}

func newBandEvidence(edges, t60 []float64) *bandEvidence {
	bands := len(edges) - 1
	e := &bandEvidence{edges: edges, octaves: len(t60), cost: make([]curve, bands), offset: make([]float64, bands)}

	for b := range e.offset {
		e.offset[b] = -dB(t60[min(b, len(t60)-1)])
	}

	return e
}

// addEvents adds the curves of one of channels channels, and returns the
// number of events. The two channels of a pair hear the same source, so
// their costs are averaged, not summed.
func (e *bandEvidence) addEvents(curves [][][]curve, channels int) int {
	events := 0

	for b, candidates := range curves {
		sum := sumEvents(candidates)
		events += len(candidates[0])

		for g := range sum {
			e.cost[b][g] += sum[g] / float64(channels)
		}
	}

	return events
}

// sumEvents adds the curves of the events of one band, each relative to its
// least value and limited to curveClip, scales the sum by curveTemper and
// averages the likelihood over the candidates.
func sumEvents(candidates [][]curve) curve {
	sums := make([]curve, len(candidates))

	for e := range candidates[0] {
		least := math.Inf(1)

		for _, events := range candidates {
			least = math.Min(least, slices.Min(events[e][:]))
		}

		for c, events := range candidates {
			for g, v := range events[e] {
				sums[c][g] += curveTemper * math.Min(v-least, curveClip)
			}
		}
	}

	least := math.Inf(1)
	for _, s := range sums {
		least = math.Min(least, slices.Min(s[:]))
	}

	var out curve

	for g := range out {
		likelihood := 0.0
		for _, s := range sums {
			likelihood += math.Exp(-(s[g] - least) / 2)
		}

		out[g] = -2 * math.Log(likelihood/float64(len(sums))+1e-300)
	}

	return out
}

// ratios returns the ratio of reverberant over direct energy per band and the
// standard deviation in dB of the common level of the bands.
//
// The model of the ratio of band b in dB is a level common to all bands plus
// offset[b] plus a deviation of ratioBandDB. The common level is the mean of
// its posterior on a grid, and the ratio of a band the mean of its own
// posterior given that level.
func (e *bandEvidence) ratios() (r []float64, spread float64) {
	var levels, logs []float64

	for d := -commonRangeDB; d <= commonRangeDB; d += commonStepDB {
		l := -d * d / (2 * ratioPriorDB * ratioPriorDB)

		for b := range e.octaves {
			sum, norm := 0.0, 0.0

			for z := -2.0; z <= 2; z += 0.5 {
				w := math.Exp(-z * z / 2)
				sum += w * math.Exp(-e.cost[b].at(d+e.offset[b]+z*ratioBandDB)/2)
				norm += w
			}

			l += math.Log(sum/norm + 1e-300)
		}

		levels = append(levels, d)
		logs = append(logs, l)
	}

	level, spread := posterior(levels, logs)
	r = make([]float64, len(e.cost))

	for b := range r {
		sd := ratioBandDB
		if b >= e.octaves {
			sd = ratioTopDB
		}

		var at, l []float64

		for d := ratioLow; d <= ratioAt(ratioCount-1); d += commonStepDB / 2 {
			z := (d - level - e.offset[b]) / sd
			at = append(at, d)
			l = append(l, -z*z/2-e.cost[b].at(d)/2)
		}

		d, _ := posterior(at, l)
		r[b] = math.Pow(10, -d/10)
	}

	return r, spread
}

// posterior returns the mean and the standard deviation over the values at of
// the distribution with the given logarithms.
func posterior(at, logs []float64) (mean, sd float64) {
	most := slices.Max(logs)
	sum, first, second := 0.0, 0.0, 0.0

	for i, l := range logs {
		p := math.Exp(l - most)
		sum += p
		first += p * at[i]
		second += p * at[i] * at[i]
	}

	mean = first / sum

	return mean, math.Sqrt(math.Max(0, second/sum-mean*mean))
}

// reading estimates the band that the source excites and turns the ratios per
// band into EnergyRatio and DRR.
func (est *RoomEstimate) reading(y [][]float64, e *bandEvidence, r []float64, spread float64) error {
	fs := float64(est.SampleRate)

	band, err := sourceBand(y, est.SampleRate, e.edges, r)
	if err != nil {
		return err
	}

	est.Band = band

	// The scores count every excited frequency alike, whatever the level of
	// the source there.
	sum, width := 0.0, 0.0

	for b, v := range r {
		w := covered(band, e.edges[b], e.edges[b+1])
		sum += w * v
		width += w
	}

	if !(width > 0) {
		est.Status = StatusNoEnergy

		return nil
	}

	window, late, err := pulseShares(band, fs)
	if err != nil {
		return err
	}

	ratio := -dB(sum / width)
	if ratio > maxRatioDB {
		est.Status = StatusNoDecay
		est.Band = metrics.Band{}

		return nil
	}

	est.Spread = spread
	half := halfWidth(spread, len(y))
	read := func(d float64) float64 { return dB(window / (late + math.Pow(10, -d/10))) }

	est.EnergyRatio = Interval{Value: ratio, Low: ratio - half, High: ratio + half}
	est.DRR = Interval{Value: read(ratio), Low: read(ratio - half), High: read(ratio + half)}

	return nil
}

// sourceBand returns the band that the source excites. Over the whole of a
// recording the energy of the reverberation is r times that of the direct
// sound in every band, so the spectrum of the source is that of the recording
// over 1 + r. Without that step the band is wrong in a room: at low
// frequencies, where the walls absorb little and the reflections add in
// phase, r is large, the largest value of the spectrum rises, and the upper
// end of the band falls below the range. The correction runs linearly in dB
// over the logarithm of the frequency between the centres of the bands. The
// channels are read one after the other, so that their spectra add.
func sourceBand(y [][]float64, sampleRate int, edges, r []float64) (metrics.Band, error) {
	n := 2
	for n < len(y[0]) {
		n *= 2
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return metrics.Band{}, fmt.Errorf("params: source spectrum: %w", err)
	}

	centres := make([]float64, len(r))
	gains := make([]float64, len(r))

	for b := range r {
		centres[b] = math.Log(edges[b]*edges[b+1]) / 2
		gains[b] = -math.Log(1+r[b]) / 2
	}

	var dry []float64

	buf := make([]float64, n)
	bins := make([]complex128, plan.SpectrumLen())

	for _, x := range y {
		clear(buf)
		copy(buf, x)

		err = plan.Forward(bins, buf)
		if err != nil {
			return metrics.Band{}, fmt.Errorf("params: source spectrum: %w", err)
		}

		for k := range bins {
			f := math.Log(math.Max(float64(k), 0.5) * float64(sampleRate) / float64(n))
			bins[k] *= complex(math.Exp(interpolate(centres, gains, f)), 0)
		}

		err = plan.Inverse(buf, bins)
		if err != nil {
			return metrics.Band{}, fmt.Errorf("params: source spectrum: %w", err)
		}

		dry = append(dry, buf[:len(x)]...)
	}

	band, err := metrics.ExcitedBand(dry, sampleRate, metrics.Options{})
	if err != nil {
		return metrics.Band{}, fmt.Errorf("params: source band: %w", err)
	}

	return band, nil
}

// interpolate returns the value at x of the line through the points (xs, ys),
// xs rising, held outside them.
func interpolate(xs, ys []float64, x float64) float64 {
	i, _ := slices.BinarySearch(xs, x)

	switch i {
	case 0:
		return ys[0]
	case len(xs):
		return ys[len(ys)-1]
	}

	w := (x - xs[i-1]) / (xs[i] - xs[i-1])

	return ys[i-1]*(1-w) + ys[i]*w
}

// pulseShares returns the shares of the energy of a unit impulse, limited to
// the band by a brick wall as metrics.ChannelReport.DRRBand does, that fall
// from its centre to the end of the direct-sound window and after that. The
// rest, about half in a narrow band, comes before the centre and does not
// count. For the full band they are 1 and 0.
func pulseShares(band metrics.Band, fs float64) (window, late float64, err error) {
	n := 2
	for float64(n) < 2*fs {
		n *= 2
	}

	plan, err := algofft.NewPlanReal64(n)
	if err != nil {
		return 0, 0, fmt.Errorf("params: band pulse: %w", err)
	}

	bins := make([]complex128, plan.SpectrumLen())
	for k := range bins {
		if band.Contains(float64(k) * fs / float64(n)) {
			bins[k] = 1
		}
	}

	pulse := make([]float64, n)

	err = plan.Inverse(pulse, bins)
	if err != nil {
		return 0, 0, fmt.Errorf("params: band pulse: %w", err)
	}

	end := int(math.Round(mir.DefaultDRRWindowMs * 1e-3 * fs))
	total := 0.0

	for i, v := range pulse {
		total += v * v

		switch {
		case i <= end:
			window += v * v
		case i < n/2:
			late += v * v
		}
	}

	return window / total, late / total, nil
}

const (
	// The half-width in dB of the interval of the ratio is
	// factor·√(floor² + spread²), spread the standard deviation of the
	// common level. The floor stands for what the spread does not see,
	// above all a room whose energy does not decay along one exponential.
	// For a pair the coherence makes the spread nearly the same in every
	// recording, so the floor is large and the width nearly constant.
	// TestParamsDRRCalibration in bench derives the numbers from its
	// development set.
	spreadFloorMono   = 0.9
	widthFactorMono   = 4.55
	spreadFloorStereo = 2.5
	widthFactorStereo = 2.05

	// maxRatioDB is the ratio from which on the reverberation is not told
	// from none: the grid of the event model ends at 24 dB.
	maxRatioDB = 20.0
)

// halfWidth returns the half-width in dB of the interval of the ratio.
func halfWidth(spread float64, channels int) float64 {
	if channels == 2 {
		return widthFactorStereo * math.Hypot(spreadFloorStereo, spread)
	}

	return widthFactorMono * math.Hypot(spreadFloorMono, spread)
}
