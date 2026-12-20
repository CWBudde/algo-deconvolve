package bench

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"sort"

	"github.com/cwbudde/algo-acoustics/acoustics"
	"github.com/cwbudde/algo-acoustics/directivity"
	"github.com/cwbudde/algo-acoustics/geometry"
	"github.com/cwbudde/algo-acoustics/hybrid"
	air "github.com/cwbudde/algo-acoustics/ir"
	"github.com/cwbudde/algo-acoustics/ism"
	ametrics "github.com/cwbudde/algo-acoustics/metrics"
	"github.com/cwbudde/algo-acoustics/raytrace"
	"github.com/cwbudde/algo-acoustics/scene"
)

const (
	// defaultMixingTime is the time in seconds at which a room IR changes
	// from image sources to the ray-traced late field.
	defaultMixingTime = 0.08
	// defaultRays is the number of rays of the late field.
	defaultRays = 4000
	// receiverRadius is the radius in metres of the sphere that collects the
	// rays in a room of receiverVolume or less. In a larger room it grows
	// with the cube root of the volume (see resolvedRoom.radius).
	receiverRadius = 0.25
	// receiverVolume is the volume in m³ up to which receiverRadius applies:
	// the shoebox of 6 × 4.5 × 2.8 m of Grid.
	receiverVolume = 75.6
	// matchWindow is the length in seconds of the window before the mixing
	// time in which the late field is scaled to the image sources.
	matchWindow = 0.03
	// minMatchWindow is the shortest such window that is accepted.
	minMatchWindow = 0.01
	// directGuard is the time after the direct path that the window skips.
	directGuard = 0.005
	// roomTrimDB is the remaining energy, below the total, at which a room
	// IR is cut.
	roomTrimDB = 100.0
	// durationT60s is the rendered length after the mixing time, in units
	// of the longest reverberation time of the bands by Eyring's formula
	// with the air term (see RoomConfig.EyringT60).
	durationT60s = 1.5
	// minRoomDuration is the shortest rendered length after the mixing time,
	// in seconds.
	minRoomDuration = 0.3
	// maxRoomDuration is the longest rendered length after the mixing time,
	// in seconds; a room whose decay needs more is rejected.
	maxRoomDuration = 8.0
	// airTemperature and airHumidity are the conditions at which the ray
	// tracer of algo-acoustics applies the absorption of the air: 20 °C and
	// a relative humidity of 50 %. They are not exported there.
	airTemperature = 20.0
	airHumidity    = 0.5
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
	// Rays is the number of rays of the late field. Zero selects 4000. The
	// receiving sphere grows with the room (see RoomIR), so the rays need
	// not.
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
// The decay follows Eyring's formula with the air term (see
// RoomConfig.EyringT60) when the walls scatter: in the three halls of Grid
// (scattering 0.5, 350 m³ to 8960 m³, T60 1.2 s to 3 s) the T30 of the IR is
// within 3.7 % of it in every octave band from 63 Hz to 4 kHz, measured with
// band filters of order 16 (TestGridRoomsDecayLikeEyring); in the hall of
// 3 s the energy histogram of the ray tracer is within 2.5 % of it in every
// band up to 8 kHz (TestRoomRayTracerCarriesLongDecays). Walls that scatter
// little leave a late field that is not diffuse, as in a specular shoebox,
// and it decays more slowly: the rooms of Grid with a scattering of 0.1 read
// 4 % to 46 % above the formula from 125 Hz to 2 kHz. The 8 kHz
// band of the IR reads long, by 2.5 % to 11.4 % in the halls with filters of
// order 16, because energy of the slower 4 kHz band reaches it (see
// TestGridRoomsDecayLikeEyring). Before algo-acoustics
// v0.3.0, its air absorption was 2 to 840 times too strong, and the decay
// was up to three times as fast as the formula.
//
// The length follows from the decay: the mixing time plus 1.5 times the
// longest T60 of the bands by Eyring's formula, at least 0.3 s, and then cut
// where the remaining energy is 100 dB below the total. Cut to 85 % of that
// length, no T30 of the rooms of Grid changes by more than 1.3 %; cut at
// 80 dB below the total, the 63 Hz band of a damped room has no T30 left. A
// decay that needs more than 8 s is rejected. The ray tracer runs without a
// limit on the bounces, with 4000 rays and a receiving sphere of 0.25 m that
// grows with the cube root of the volume above 75.6 m³ (1.23 m in the hall
// of 3 s).
//
// Four things are this package's choice and not algo-acoustics':
//   - The samples before each direct path are set to zero. With walls whose
//     absorption depends on frequency, algo-acoustics renders a reflection
//     through zero-phase band filters, which ring ahead of it as much as
//     after it; what falls before the direct path was 82 dB to 112 dB below
//     it in the rooms of Grid. More than −60 dB there is reported as an
//     error, and nothing is cut. Close to two walls this happens: the first
//     reflections graze the walls, arrive a fraction of a millisecond after
//     the direct path, and their reflection factor differs strongly between
//     the bands (and changes sign), so their ringing reaches 14 dB to 30 dB
//     below the direct path before it. Cutting that would remove part of a
//     reflection, so RoomIR fails instead
//     (TestRoomIRDirectPathNearTwoWalls). With one absorption for all bands
//     a reflection is one sample and the geometry works.
//   - The late field is the noise of hybrid.HistogramToPoissonBuffer, band
//     by band, and not that of RaytraceEngine.RenderMono, whose
//     EnergyHistogram.ToLateMono fills every bin with white noise from
//     t = 0: with algo-acoustics v0.3.0 that puts 3 % to 16 % of the energy
//     of the late field ahead of the direct sound in the rooms of Grid
//     (TestLateFieldFindingsOfAlgoAcoustics).
//   - The late field is scaled so that, in the 30 ms before the mixing time,
//     it has the energy of the image sources in the same window. The image
//     sources of algo-acoustics do not lose energy to scattering, so they
//     carry what the walls do not absorb, specular and scattered together.
//     Across the mixing time the level of the halls of Grid falls by the
//     decay of the room within 1.9 dB (TestGridRoomsLevelAtTheMixingTime
//     holds 3 dB). The
//     window needs image sources: the halls of 2 s and 3 s move the mixing
//     time to 0.1 s and 0.2 s, which leaves 43 and 63 of them in it.
//     algo-acoustics' own Renderer aligns the two parts by
//     hybrid.AlignLateTail, which sets the late field too loud by about
//     10·lg(480/N) for N image sources in the 10 ms before the mixing time:
//     with v0.3.0 by +8 dB to +13 dB in the halls of Grid.
//   - The two parts are joined by hybrid.CombineBuffers, a linear crossfade of
//     10 ms around the mixing time.
//
// The image sources of algo-acoustics have no air absorption. Up to the
// mixing time this leaves the 8 kHz band of the early part up to 7 dB too
// loud in the hall of 3 s (0.2 s of air at 105 dB/km), and less in the
// smaller rooms.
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
	// eyring is the reverberation time of each band by Eyring's formula
	// with the air term.
	eyring   []float64
	mixing   float64
	duration float64
	order    int
	rays     int
	// radius is the radius in metres of the receiving sphere of the ray
	// tracer.
	radius float64
}

func (cfg RoomConfig) resolve() (*resolvedRoom, error) {
	absorption, err := cfg.validate()
	if err != nil {
		return nil, err
	}

	room := &resolvedRoom{cfg: cfg, absorption: absorption, mixing: cfg.MixingTime, rays: cfg.Rays}

	if room.mixing == 0 {
		room.mixing = defaultMixingTime
	}

	volume := cfg.Size[0] * cfg.Size[1] * cfg.Size[2]

	if room.rays == 0 {
		room.rays = defaultRays
	}

	room.radius = receiverRadius * math.Cbrt(math.Max(1, volume/receiverVolume))

	room.eyring, err = eyringT60(cfg.Size, room.absorption)
	if err != nil {
		return nil, err
	}

	// Written so that a NaN fails too.
	longest := slices.Max(room.eyring)
	if !(longest*durationT60s <= maxRoomDuration) {
		return nil, fmt.Errorf("bench: a reverberation time of %.2f s needs %.2f s to render, more than %g s",
			longest, longest*durationT60s, maxRoomDuration)
	}

	room.duration = room.mixing + math.Max(longest*durationT60s, minRoomDuration)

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

// validate checks the configuration and returns the absorption of each band
// of acoustics.Octave8.
func (cfg RoomConfig) validate() ([]float64, error) {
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

	absorption := make([]float64, bands)

	for b := range absorption {
		a := cfg.Absorption[min(b, len(cfg.Absorption)-1)]
		if !(a > 0 && a < 1) {
			return nil, fmt.Errorf("bench: absorption of band %d must be between 0 and 1, got %g", b, a)
		}

		absorption[b] = a
	}

	return absorption, nil
}

// roomParts holds the intermediate results of rendering one microphone.
type roomParts struct {
	// events are the image sources up to the order that the mixing time
	// needs.
	events []air.Event
	// early is the rendering of events by ir.RenderMono.
	early *air.Buffer
	// histogram is the energy histogram of the ray tracer.
	histogram *raytrace.EnergyHistogram
	// late is the noise of hybrid.HistogramToPoissonBuffer, not yet scaled.
	late *air.Buffer
	// from and mix are the first sample and the end of the window in which
	// late is scaled to early.
	from, mix int
	// gain is the amplitude factor that gives late the energy of early in
	// that window.
	gain float64
}

// parts renders the image sources and the late field of one microphone and
// computes the gain of the late field; render joins them.
func (r *resolvedRoom) parts(receiver [3]float64, seed int64) (*roomParts, error) {
	spec := acoustics.Octave8
	fs := r.cfg.SampleRate
	sc := r.scene(receiver)

	events, err := ism.ISMSolver{}.Solve(sc, ism.ISMConfig{
		MaxOrder:     r.order,
		SpeedOfSound: acoustics.SpeedOfSound,
		BandSpec:     spec,
	})
	if err != nil {
		return nil, fmt.Errorf("image sources: %w", err)
	}

	early, err := air.RenderMono(events, air.RenderConfig{SampleRate: fs, DurationSeconds: r.duration, BandSpec: spec})
	if err != nil {
		return nil, fmt.Errorf("render image sources: %w", err)
	}

	tracer := raytrace.RayTracer{
		Config: raytrace.LaunchConfig{
			NumRays:        r.rays,
			MaxBounces:     math.MaxInt32,
			MaxTimeSeconds: r.duration,
			SpeedOfSound:   acoustics.SpeedOfSound,
		},
		Scene:          sc,
		ReceiverRadius: r.radius,
	}

	histogram, err := tracer.Trace()
	if err != nil {
		return nil, fmt.Errorf("ray tracing: %w", err)
	}

	volume := r.cfg.Size[0] * r.cfg.Size[1] * r.cfg.Size[2]
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // reproducible test signals, not security randomness

	late, err := hybrid.HistogramToPoissonBuffer(histogram, volume, spec, fs, rng)
	if err != nil {
		return nil, fmt.Errorf("render late field: %w", err)
	}

	arrival := distance(r.cfg.Source, receiver) / acoustics.SpeedOfSound
	mix := int(r.mixing * float64(fs))
	from := max(mix-int(matchWindow*float64(fs)), int((arrival+directGuard)*float64(fs)))

	if mix-from < int(minMatchWindow*float64(fs)) || mix > len(late.Samples) || mix > len(early.Samples) {
		return nil, fmt.Errorf("mixing time %g s is too early for a direct path at %.3f s", r.mixing, arrival)
	}

	earlyEnergy, lateEnergy := energy(early.Samples[from:mix]), energy(late.Samples[from:mix])
	if earlyEnergy <= 0 || lateEnergy <= 0 {
		return nil, errors.New("no energy before the mixing time to scale the late field by")
	}

	return &roomParts{
		events:    events,
		early:     early,
		histogram: histogram,
		late:      late,
		from:      from,
		mix:       mix,
		gain:      math.Sqrt(earlyEnergy / lateEnergy),
	}, nil
}

// render returns the unscaled IR of one microphone, its image sources before
// the mixing time, and the sample index of the direct path (see directSample).
func (r *resolvedRoom) render(receiver [3]float64, seed int64) ([]float64, []Echo, int, error) {
	p, err := r.parts(receiver, seed)
	if err != nil {
		return nil, nil, 0, err
	}

	for i := range p.late.Samples {
		p.late.Samples[i] *= p.gain
	}

	combined := hybrid.CombineBuffers(p.early, p.late, hybrid.HybridConfig{
		CrossoverMode:        hybrid.TimeBased,
		CrossoverTimeSeconds: r.mixing,
	})
	if combined == nil {
		return nil, nil, 0, errors.New("the early and the late part could not be combined")
	}

	direct, err := directSample(p.events, r.cfg.SampleRate)
	if err != nil {
		return nil, nil, 0, err
	}

	var echoes []Echo

	for _, e := range p.events {
		if e.TimeSeconds < r.mixing {
			echoes = append(echoes, Echo{Delay: e.TimeSeconds, Gain: e.Amplitude * meanGain(e.BandGain)})
		}
	}

	sort.SliceStable(echoes, func(i, j int) bool { return echoes[i].Delay < echoes[j].Delay })

	return combined.Samples, echoes, direct, nil
}

// scene returns the scene of algo-acoustics for one microphone.
func (r *resolvedRoom) scene(receiver [3]float64) *scene.Scene {
	scattering := make([]float64, len(r.absorption))
	for b := range scattering {
		scattering[b] = r.cfg.Scattering
	}

	walls := [6]string{roomMaterial, roomMaterial, roomMaterial, roomMaterial, roomMaterial, roomMaterial}
	return &scene.Scene{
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
		BandSpec:   acoustics.Octave8,
		SampleRate: r.cfg.SampleRate,
	}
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

// EyringT60 returns the reverberation time in seconds of each band of
// TailBands (acoustics.Octave8, 63 Hz to 8 kHz) by Eyring's formula with the
// air term (H. Kuttruff, Room Acoustics, 6th ed., 2016, chapter 5):
//
//	T60 = 24·ln(10)/c · V / (−S·ln(1 − α) + 4·m·V)
//
// with the volume V, the surface S, the absorption α of the band and the
// energy attenuation constant m = α_air/(10·log10 e) of the air in 1/m. The
// wall part is metrics.EyringRT60 of algo-acoustics; α_air is
// raytrace.AlphaAirISO9613_1 at 20 °C and 50 % relative humidity, the
// conditions at which the ray tracer applies it. Eyring's formula assumes a
// diffuse field: it is the decay of the late field with scattering walls,
// not with walls that scatter little (see RoomIR). metrics.EyringRT60 takes
// 0.161 s/m for 24·ln(10)/c, which is 0.16110 s/m at 343 m/s.
//
// It fails only for a configuration that RoomIR rejects for another reason
// than its length: it returns the T60 of a room too live to render.
func (cfg RoomConfig) EyringT60() ([]float64, error) {
	absorption, err := cfg.validate()
	if err != nil {
		return nil, err
	}

	return eyringT60(cfg.Size, absorption)
}

// eyringT60 computes RoomConfig.EyringT60 for a shoebox of the given size
// and an absorption per band of acoustics.Octave8.
func eyringT60(size [3]float64, absorption []float64) ([]float64, error) {
	stats := ametrics.RoomStats{
		Volume:      size[0] * size[1] * size[2],
		SurfaceArea: 2 * (size[0]*size[1] + size[0]*size[2] + size[1]*size[2]),
		AlphaByBand: absorption,
	}

	t60 := make([]float64, len(absorption))

	for b, f := range acoustics.Octave8.CenterFreqs[:len(absorption)] {
		walls, err := ametrics.EyringRT60(stats, b)
		if err != nil {
			return nil, fmt.Errorf("bench: band %d: %w", b, err)
		}

		// 1/T60 is a rate of decay, and the air adds m·c/(6·ln 10) to it.
		m := raytrace.AlphaAirISO9613_1(f, airTemperature, airHumidity) / (10 * math.Log10(math.E))
		t60[b] = 1 / (1/walls + m*acoustics.SpeedOfSound/(6*math.Ln10))
	}

	return t60, nil
}
