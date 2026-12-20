package bench

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/cwbudde/algo-acoustics/acoustics"
	"github.com/cwbudde/algo-acoustics/directivity"
	"github.com/cwbudde/algo-acoustics/geometry"
	"github.com/cwbudde/algo-acoustics/hybrid"
	air "github.com/cwbudde/algo-acoustics/ir"
	"github.com/cwbudde/algo-acoustics/ism"
	"github.com/cwbudde/algo-acoustics/raytrace"
	"github.com/cwbudde/algo-acoustics/scene"
)

const (
	// defaultMixingTime is the time in seconds at which a room IR changes
	// from image sources to the ray-traced late field.
	defaultMixingTime = 0.08
	// defaultRays is the number of rays of the late field.
	defaultRays = 4000
	// matchWindow is the length in seconds of the window before the mixing
	// time in which the late field is scaled to the image sources.
	matchWindow = 0.03
	// minMatchWindow is the shortest such window that is accepted.
	minMatchWindow = 0.01
	// directGuard is the time after the direct path that the window skips.
	directGuard = 0.005
	// roomTrimDB is the remaining energy, below the total, at which a room
	// IR is cut.
	roomTrimDB = 80.0
	// maxRoomDuration limits the rendered length in seconds.
	maxRoomDuration = 3.0
	// minWallDistance is the smallest distance in metres of a source or
	// microphone from a wall, and of a microphone from the source.
	minWallDistance = 0.05
	// preRingLimit is the largest magnitude, relative to the direct path of
	// the same channel, that is removed ahead of a direct path (−60 dB).
	preRingLimit = 1e-3
	// maxImageOrder limits the order of the image sources. Their number, and
	// with it the time to render, grows with the cube of the order.
	maxImageOrder = 64
	roomMaterial  = "wall"
)

// Echo is one discrete arrival of the image-source model.
type Echo struct {
	// Delay is the arrival time in seconds from the start of the IR. It is
	// not rounded to a sample.
	Delay float64
	// Gain is the amplitude in the scale of the IR: the spreading loss times
	// the reflection factors of the walls, averaged over the bands of
	// TailBands.
	Gain float64
}

// RoomConfig describes a shoebox room with one source and one microphone, or
// two microphones as a spaced pair. Positions are in metres from one corner:
// x along the width, y along the depth, z along the height.
type RoomConfig struct {
	SampleRate int
	// Size is the width, depth and height in metres.
	Size [3]float64
	// Absorption is the energy absorption coefficient of all six walls,
	// either one value for all bands or one per band of TailBands.
	Absorption []float64
	// Scattering is the scattering coefficient of all walls, 0 to 1.
	Scattering float64
	Source     [3]float64
	// Receivers holds one or two microphone positions.
	Receivers [][3]float64
	// MixingTime is the time in seconds at which the IR changes from image
	// sources to the ray-traced late field. Zero selects 80 ms. The image
	// sources must be complete up to it, which takes an order of about
	// c·MixingTime divided by the smallest room dimension; an order above 64
	// is rejected.
	MixingTime float64
	// Rays is the number of rays of the late field. Zero selects 4000.
	Rays int
	// Seed selects the noise of the late field. It does not change the image
	// sources or the ray paths.
	Seed int64
}

// RoomIR renders the impulse response of a shoebox room with algo-acoustics:
// image sources (ism.ISMSolver, rendered by ir.RenderMono) up to the mixing
// time, and after it a ray-traced energy histogram turned into band-wise
// noise (raytrace.RayTracer, hybrid.HistogramToPoissonBuffer).
//
// Normalisation (definition A of docs/research.md §3): the direct path of
// channel 0 is 1.0 at PreDelay[0] and the samples before it are zero. A
// second channel is divided by the same factor, so it keeps its level and
// delay relative to channel 0. PreDelay comes from the geometry, not from the
// largest sample: it is the sample nearest to the arrival time of the direct
// image source, which is where algo-acoustics renders it. Far from the source
// in a live room, or close to two walls, a reflection can exceed the direct
// path. A reflection whose path is so little longer that it falls on the same
// sample is part of that sample: the sample is still 1.0, and the gain of the
// direct path in IR.Echoes is then not 1. The scale of the whole IR then
// follows the sum of the image sources on that sample, not the direct path:
// 5 cm from two walls and 2 m from the source, the two first reflections
// fall on the direct sample and the direct image source is 0.618 of it, so
// the IR is 4.2 dB lower than with the direct path alone at 1.0
// (TestRoomIRReflectionOnTheDirectSample).
//
// IR.Echoes lists the image sources that arrive before the mixing time.
//
// Four things are this package's choice and not algo-acoustics':
//   - The samples before each direct path are set to zero. With walls whose
//     absorption depends on frequency, algo-acoustics renders a reflection
//     through zero-phase band filters, which ring ahead of it as much as
//     after it; what falls before the direct path was 82 dB to 103 dB below
//     it in the rooms of Grid. More than −60 dB there is reported as an
//     error, and nothing is cut. Close to two walls this happens: the first
//     reflections graze the walls, arrive a fraction of a millisecond after
//     the direct path, and their reflection factor differs strongly between
//     the bands (and changes sign), so their ringing reaches 14 dB to 30 dB
//     below the direct path before it. Cutting that would remove part of a
//     reflection, so RoomIR fails instead
//     (TestRoomIRDirectPathNearTwoWalls). With one absorption for all bands
//     a reflection is one sample and the geometry works.
//   - The late field is scaled so that, in the 30 ms before the mixing time,
//     it has the energy of the image sources in the same window. Its level is
//     therefore that of the specular field; with scattering walls the diffuse
//     energy before the mixing time is missing. algo-acoustics' own Renderer
//     aligns the two parts differently and left a step of about +5 dB at the
//     mixing time in these rooms.
//   - The IR is cut where the remaining energy is 80 dB below the total.
//   - The two parts are joined by hybrid.CombineBuffers, a linear crossfade of
//     10 ms around the mixing time.
//
// The decay is whatever the ray tracer of algo-acoustics v0.2.0 gives. It is
// faster than Sabine's or Eyring's formula predicts for the same walls (by a
// factor of two at an absorption of 0.1), so the reverberation time of a room
// IR must be measured from the IR and not computed from the configuration.
func RoomIR(cfg RoomConfig) (*IR, error) {
	room, err := cfg.resolve()
	if err != nil {
		return nil, err
	}

	h := &IR{SampleRate: cfg.SampleRate}

	for c, receiver := range cfg.Receivers {
		// 2·seed + channel: no microphone of one seed shares its late noise
		// with a microphone of the next seed.
		samples, echoes, direct, err := room.render(receiver, 2*cfg.Seed+int64(c))
		if err != nil {
			return nil, fmt.Errorf("bench: microphone %d: %w", c, err)
		}

		h.Channels = append(h.Channels, samples)
		h.Echoes = append(h.Echoes, echoes)
		h.PreDelay = append(h.PreDelay, direct)
	}

	scale := h.Channels[0][h.PreDelay[0]]
	if scale == 0 || math.IsNaN(scale) {
		return nil, errors.New("bench: the direct path of microphone 0 is zero")
	}

	for c := range h.Channels {
		for i := range h.Channels[c] {
			h.Channels[c][i] /= scale
		}

		for i := range h.Echoes[c] {
			h.Echoes[c][i].Gain /= scale
		}
	}

	err = clearBeforeDirect(h)
	if err != nil {
		return nil, err
	}

	trimIR(h)

	err = h.validate()
	if err != nil {
		return nil, err
	}

	return h, nil
}

// clearBeforeDirect sets the samples before each direct path to zero. It
// fails, and changes nothing, if one of them exceeds preRingLimit times the
// direct path of its own channel: that is either sound or the ringing of a
// reflection that is too loud to be cut away (see RoomIR).
func clearBeforeDirect(h *IR) error {
	for c, x := range h.Channels {
		pre := h.PreDelay[c]
		limit := preRingLimit * math.Abs(x[pre])
		above, worst, at := 0, 0.0, 0

		for i := range pre {
			if math.Abs(x[i]) > limit {
				above++

				if math.Abs(x[i]) > worst {
					worst, at = math.Abs(x[i]), i
				}
			}
		}

		if above > 0 {
			return preRingError(h, c, above, 20*math.Log10(worst/math.Abs(x[pre])), pre-at)
		}
	}

	for c, x := range h.Channels {
		clear(x[:h.PreDelay[c]])
	}

	return nil
}

// preRingError describes samples before the direct path of channel c that
// exceed preRingLimit: their number, the level in dB of the largest relative
// to the direct path, and how many samples before the direct path it is.
// With the image sources of the channel it names the first reflection,
// whose band filters are the usual cause.
func preRingError(h *IR, c, above int, levelDB float64, before int) error {
	msg := fmt.Sprintf("bench: microphone %d has %d samples above %.0f dB of its direct path before it; the largest is at %.1f dB, "+
		"%d sample(s) before the direct path", c, above, 20*math.Log10(preRingLimit), levelDB, before)

	if c < len(h.Echoes) && len(h.Echoes[c]) > 1 && h.Echoes[c][0].Gain != 0 {
		direct, first := h.Echoes[c][0], h.Echoes[c][1]
		msg += fmt.Sprintf("; the first reflection arrives %.3f ms after the direct path with %.3f times the gain of the direct image source,"+
			" and algo-acoustics renders a reflection whose absorption depends on frequency through zero-phase band filters, which ring"+
			" ahead of it; RoomIR does not cut a reflection to get past this (see its documentation)",
			1000*(first.Delay-direct.Delay), first.Gain/direct.Gain)
	}

	return errors.New(msg)
}

// resolvedRoom is a validated RoomConfig with its defaults filled in.
type resolvedRoom struct {
	cfg        RoomConfig
	absorption []float64
	mixing     float64
	duration   float64
	order      int
	rays       int
}

func (cfg RoomConfig) resolve() (*resolvedRoom, error) {
	bands := len(acoustics.Octave8.CenterFreqs)

	switch {
	case cfg.SampleRate <= 0:
		return nil, errors.New("bench: sample rate must be positive")
	case len(cfg.Absorption) != 1 && len(cfg.Absorption) != bands:
		return nil, fmt.Errorf("bench: absorption needs 1 or %d values, got %d", bands, len(cfg.Absorption))
	case !(cfg.Scattering >= 0 && cfg.Scattering <= 1):
		return nil, errors.New("bench: scattering must be between 0 and 1")
	case len(cfg.Receivers) != 1 && len(cfg.Receivers) != 2:
		return nil, fmt.Errorf("bench: a room needs 1 or 2 microphones, got %d", len(cfg.Receivers))
	case cfg.Rays < 0:
		return nil, errors.New("bench: the number of rays must not be negative")
	case cfg.MixingTime < 0 || math.IsNaN(cfg.MixingTime) || math.IsInf(cfg.MixingTime, 0):
		return nil, errors.New("bench: mixing time must be finite and not negative")
	}

	for axis, size := range cfg.Size {
		if !(size > 2*minWallDistance) || math.IsInf(size, 0) {
			return nil, fmt.Errorf("bench: room size %g on axis %d is too small or not finite", size, axis)
		}
	}

	points := append([][3]float64{cfg.Source}, cfg.Receivers...)
	for i, p := range points {
		for axis, v := range p {
			if !(v >= minWallDistance && v <= cfg.Size[axis]-minWallDistance) {
				return nil, fmt.Errorf("bench: position %d is not at least %g m inside the room on axis %d",
					i, minWallDistance, axis)
			}
		}

		if i > 0 && distance(cfg.Source, p) < minWallDistance {
			return nil, fmt.Errorf("bench: microphone %d is closer than %g m to the source", i-1, minWallDistance)
		}
	}

	room := &resolvedRoom{cfg: cfg, absorption: make([]float64, bands), mixing: cfg.MixingTime, rays: cfg.Rays}

	least := 1.0

	for b := range room.absorption {
		a := cfg.Absorption[min(b, len(cfg.Absorption)-1)]
		if !(a > 0 && a < 1) {
			return nil, fmt.Errorf("bench: absorption of band %d must be between 0 and 1, got %g", b, a)
		}

		room.absorption[b] = a
		least = math.Min(least, a)
	}

	if room.mixing == 0 {
		room.mixing = defaultMixingTime
	}

	if room.rays == 0 {
		room.rays = defaultRays
	}

	// Eyring's reverberation time of the least absorbing band bounds the
	// length: the ray tracer decays faster than that.
	volume := cfg.Size[0] * cfg.Size[1] * cfg.Size[2]
	surface := 2 * (cfg.Size[0]*cfg.Size[1] + cfg.Size[0]*cfg.Size[2] + cfg.Size[1]*cfg.Size[2])
	eyring := 0.161 * volume / (-surface * math.Log(1-least))
	room.duration = room.mixing + math.Min(math.Max(eyring, 0.3), maxRoomDuration)

	// An image source of order n is at least (n−1) times the smallest room
	// dimension away, so order N covers all arrivals before (N−1)·min/c.
	smallest := math.Min(cfg.Size[0], math.Min(cfg.Size[1], cfg.Size[2]))
	room.order = int(math.Ceil(acoustics.SpeedOfSound*room.mixing/smallest)) + 1
	if room.order > maxImageOrder {
		return nil, fmt.Errorf("bench: a mixing time of %g s in a room %g m small needs image sources of order %d, more than %d",
			room.mixing, smallest, room.order, maxImageOrder)
	}

	return room, nil
}

// render returns the unscaled IR of one microphone, its image sources before
// the mixing time, and the sample index of the direct path (see directSample).
func (r *resolvedRoom) render(receiver [3]float64, seed int64) ([]float64, []Echo, int, error) {
	spec := acoustics.Octave8
	fs := r.cfg.SampleRate

	scattering := make([]float64, len(r.absorption))
	for b := range scattering {
		scattering[b] = r.cfg.Scattering
	}

	walls := [6]string{roomMaterial, roomMaterial, roomMaterial, roomMaterial, roomMaterial, roomMaterial}
	sc := &scene.Scene{
		Room: scene.Room{
			Kind:    scene.RoomKindShoebox,
			Shoebox: &scene.Shoebox{Width: r.cfg.Size[0], Depth: r.cfg.Size[1], Height: r.cfg.Size[2], WallMaterials: walls},
		},
		Materials: map[string]scene.Material{
			roomMaterial: {Name: roomMaterial, AbsorptionByBand: r.absorption, ScatteringByBand: scattering},
		},
		Sources: []scene.Source{{
			Position:    vec(r.cfg.Source),
			Orientation: geometry.QuatIdentity(),
			Directivity: directivity.OmniModel{},
		}},
		Receivers: []scene.Receiver{{
			Position:    vec(receiver),
			Orientation: geometry.QuatIdentity(),
			Type:        scene.ReceiverOmni,
		}},
		BandSpec:   spec,
		SampleRate: fs,
	}

	events, err := ism.ISMSolver{}.Solve(sc, ism.ISMConfig{
		MaxOrder:     r.order,
		SpeedOfSound: acoustics.SpeedOfSound,
		BandSpec:     spec,
	})
	if err != nil {
		return nil, nil, 0, fmt.Errorf("image sources: %w", err)
	}

	early, err := air.RenderMono(events, air.RenderConfig{SampleRate: fs, DurationSeconds: r.duration, BandSpec: spec})
	if err != nil {
		return nil, nil, 0, fmt.Errorf("render image sources: %w", err)
	}

	tracer := raytrace.RayTracer{
		Config: raytrace.LaunchConfig{
			NumRays:        r.rays,
			MaxBounces:     math.MaxInt32,
			MaxTimeSeconds: r.duration,
			SpeedOfSound:   acoustics.SpeedOfSound,
		},
		Scene: sc,
	}

	histogram, err := tracer.Trace()
	if err != nil {
		return nil, nil, 0, fmt.Errorf("ray tracing: %w", err)
	}

	volume := r.cfg.Size[0] * r.cfg.Size[1] * r.cfg.Size[2]
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals, not security randomness

	late, err := hybrid.HistogramToPoissonBuffer(histogram, volume, spec, fs, rng)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("render late field: %w", err)
	}

	arrival := distance(r.cfg.Source, receiver) / acoustics.SpeedOfSound
	mix := int(r.mixing * float64(fs))
	from := max(mix-int(matchWindow*float64(fs)), int((arrival+directGuard)*float64(fs)))

	if mix-from < int(minMatchWindow*float64(fs)) || mix > len(late.Samples) || mix > len(early.Samples) {
		return nil, nil, 0, fmt.Errorf("mixing time %g s is too early for a direct path at %.3f s", r.mixing, arrival)
	}

	earlyEnergy, lateEnergy := energy(early.Samples[from:mix]), energy(late.Samples[from:mix])
	if earlyEnergy <= 0 || lateEnergy <= 0 {
		return nil, nil, 0, errors.New("no energy before the mixing time to scale the late field by")
	}

	gain := math.Sqrt(earlyEnergy / lateEnergy)
	for i := range late.Samples {
		late.Samples[i] *= gain
	}

	combined := hybrid.CombineBuffers(early, late, hybrid.HybridConfig{
		CrossoverMode:        hybrid.TimeBased,
		CrossoverTimeSeconds: r.mixing,
	})
	if combined == nil {
		return nil, nil, 0, errors.New("the early and the late part could not be combined")
	}

	direct, err := directSample(events, fs)
	if err != nil {
		return nil, nil, 0, err
	}

	var echoes []Echo

	for _, e := range events {
		if e.TimeSeconds < r.mixing {
			echoes = append(echoes, Echo{Delay: e.TimeSeconds, Gain: e.Amplitude * meanGain(e.BandGain)})
		}
	}

	sort.SliceStable(echoes, func(i, j int) bool { return echoes[i].Delay < echoes[j].Delay })

	return combined.Samples, echoes, direct, nil
}

// directSample returns the sample that ir.RenderMono writes the direct image
// source to. The renderer has no fractional delay: it puts every image source
// on the sample nearest to its arrival time, and the direct one, whose band
// gains are all equal, stays a single sample through the band filters. The
// largest sample near the arrival time is not used: close to two walls the
// first reflections arrive together within a millisecond and exceed the direct
// path.
func directSample(events []air.Event, fs int) (int, error) {
	for _, e := range events {
		if e.Kind == air.EventDirect {
			return int(math.Round(e.TimeSeconds * float64(fs))), nil
		}
	}

	return 0, errors.New("the image sources hold no direct path")
}

// trimIR cuts all channels where the remaining energy of every channel is
// roomTrimDB below its total, and drops trailing zeros.
func trimIR(h *IR) {
	keep := 0

	for c, x := range h.Channels {
		floor := energy(x) * math.Pow(10, -roomTrimDB/10)
		rest, end := 0.0, len(x)

		for end > h.PreDelay[c]+1 && rest+x[end-1]*x[end-1] < floor {
			end--
			rest += x[end] * x[end]
		}

		keep = max(keep, end)
	}

	for trailingZero(h, keep) {
		keep--
	}

	for c := range h.Channels {
		h.Channels[c] = h.Channels[c][:keep]
	}
}

// trailingZero reports whether sample keep−1 is zero in every channel and can
// be dropped without cutting a direct path.
func trailingZero(h *IR, keep int) bool {
	for c, x := range h.Channels {
		if keep-1 <= h.PreDelay[c] || x[keep-1] != 0 {
			return false
		}
	}

	return true
}

// meanGain returns the mean of the band gains of an image source, or 1 when
// it has none.
func meanGain(bands []float64) float64 {
	if len(bands) == 0 {
		return 1
	}

	sum := 0.0
	for _, g := range bands {
		sum += g
	}

	return sum / float64(len(bands))
}

func vec(p [3]float64) geometry.Vec3 {
	return geometry.Vec3{X: p[0], Y: p[1], Z: p[2]}
}

func distance(a, b [3]float64) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
}
