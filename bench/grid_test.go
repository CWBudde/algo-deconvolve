package bench

import (
	"hash/fnv"
	"math"
	"runtime"
	"sync"
	"testing"

	"github.com/cwbudde/algo-deconvolve/params"
)

// gridCase is one scenario of Grid as rendered once for all tests of the
// package (see gridCases).
type gridCase struct {
	Scenario Scenario
	// Case is the rendered scenario; nil if Generate failed.
	Case *Case
	// Err is the error of Generate.
	Err error
	// sum is the fingerprint of the samples right after rendering.
	sum uint64
}

var (
	gridOnce     sync.Once
	gridRendered []gridCase
)

// gridCases returns every scenario of Grid, rendered once per test binary
// and shared by all tests that walk the grid: TestGridGenerates and
// TestScoreTruthOnGrid, and the estimators of docs/decisions.md item 1.3. The first call
// renders the 120 cases, as many at a time as there are processors; later
// calls wait for it and return the same slice. The cases stay in memory
// until the test binary exits.
//
// The cases are shared, also between tests running in parallel: a test must
// only read them. Neither the slices of a Case (S, H.Channels, H.PreDelay,
// Y, Noise) nor its Scenario may be written; an estimator that changes a
// case is wrong anyway (see Estimator). checkUnchanged tells whether a case
// still holds the samples it was rendered with.
//
// The call fails the test if a scenario cannot be generated.
func gridCases(t *testing.T) []gridCase {
	t.Helper()

	gridOnce.Do(func() {
		scenarios := Grid()
		rendered := make([]gridCase, len(scenarios))
		slots := make(chan struct{}, runtime.GOMAXPROCS(0))

		var wg sync.WaitGroup

		for i, sc := range scenarios {
			slots <- struct{}{}

			wg.Go(func() {
				defer func() { <-slots }()

				c, err := sc.Generate()
				rendered[i] = gridCase{Scenario: sc, Case: c, Err: err}

				if err == nil {
					rendered[i].sum = fingerprint(c)
				}
			})
		}

		wg.Wait()

		gridRendered = rendered
	})

	for _, g := range gridRendered {
		if g.Err != nil {
			t.Fatalf("%s: %v", g.Scenario.Name, g.Err)
		}
	}

	return gridRendered
}

var (
	roomEstimatesOnce sync.Once
	roomEstimates     []*params.RoomEstimate
	errRoomEstimates  error
)

// gridRoomEstimates returns params.EstimateRoom of every scenario of Grid, in the order
// of gridCases, estimated once per test binary. The estimates are shared: a
// test must only read them.
func gridRoomEstimates(t *testing.T) []*params.RoomEstimate {
	t.Helper()

	grid := gridCases(t)

	roomEstimatesOnce.Do(func() {
		roomEstimates = make([]*params.RoomEstimate, len(grid))
		errRoomEstimates = drrParallel(len(grid), func(i int) error {
			var err error

			roomEstimates[i], err = params.EstimateRoom(grid[i].Case.Y, grid[i].Case.SampleRate, params.T60Options{})

			return err
		})
	})

	if errRoomEstimates != nil {
		t.Fatal(errRoomEstimates)
	}

	return roomEstimates
}

// checkUnchanged fails the test if the samples of the shared case differ
// from those it was rendered with.
func (g *gridCase) checkUnchanged(t *testing.T) {
	t.Helper()

	if fingerprint(g.Case) != g.sum {
		t.Errorf("%s: the shared case was changed", g.Scenario.Name)
	}
}

// fingerprint returns a hash of every sample and pre-delay of the case.
func fingerprint(c *Case) uint64 {
	h := fnv.New64a()

	var buf [8]byte

	put := func(x ...float64) {
		for _, v := range x {
			bits := math.Float64bits(v)
			for i := range buf {
				buf[i] = byte(bits >> (8 * i))
			}

			_, _ = h.Write(buf[:])
		}
	}

	put(c.S...)

	for ch := range c.Y {
		put(c.H.Channels[ch]...)
		put(float64(c.H.PreDelay[ch]))
		put(c.Y[ch]...)
		put(c.Noise[ch]...)
	}

	return h.Sum64()
}
