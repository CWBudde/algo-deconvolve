package bench

import (
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/cwbudde/algo-deconvolve/metrics"
)

// Estimator is a method under test: it turns a case into an estimate of the
// dry signal and of the impulse response.
//
// A blind estimator reads only c.Y and c.SampleRate. The oracle estimators
// that give the scores a scale (docs/decisions.md item 1.3) may read the truth, c.S and
// c.H, as well; each says in its documentation what it reads. No estimator
// may change the case.
//
// The estimate follows definition A of docs/research.md §3, like the truth
// (see IR): Estimate.S is the anechoic source, Estimate.H holds one impulse
// response per channel of c.Y with the direct path included, 1.0 in channel
// 0, and Estimate.PreDelay names the sample of the direct path per channel.
//
// Run calls Estimate for several cases at once, each from a goroutine of its
// own, so an estimator that keeps state between calls has to guard it.
type Estimator interface {
	// Name identifies the estimator in a metrics.Table.
	Name() string
	// Estimate returns the estimate for one case. An error fails this case
	// only (see Run).
	Estimate(c *Case) (*metrics.Estimate, error)
}

// Truth returns the ground truth of the case in the form metrics.Score
// takes: S, the channels of H with their pre-delays (definition A of
// docs/research.md §3, see IR) and Y. The slices are those of the case, not
// copies.
func (c *Case) Truth() *metrics.Truth {
	return &metrics.Truth{
		SampleRate: c.SampleRate,
		S:          c.S,
		H:          c.H.Channels,
		PreDelay:   c.H.PreDelay,
		Y:          c.Y,
	}
}

// Run generates every scenario once and scores every estimator on it with
// the default metrics.Options. The table has one row per scenario and
// estimator: the scenarios in the order given, and for each scenario the
// estimators in the order given. Equal arguments give an equal table,
// provided the estimators are deterministic.
//
// An estimator that fails on a scenario does not end the run. Its row holds
// the error in place of the report, whether Estimate returned the error, or
// no estimate, or an estimate that metrics.Score rejects (for example one
// with the wrong number of channels). A panic of an estimator is not caught.
//
// Run itself fails, without a table, if a scenario cannot be generated, if
// an estimator is nil, or if two estimators or two scenarios share a name:
// those are errors of the bench, not of a method under test.
//
// The scenarios are rendered and scored concurrently, as many at a time as
// there are processors.
func Run(estimators []Estimator, scenarios []Scenario) (*metrics.Table, error) {
	names := map[string]bool{}

	for i, e := range estimators {
		if e == nil {
			return nil, fmt.Errorf("bench: estimator %d is nil", i)
		}

		if names[e.Name()] {
			return nil, fmt.Errorf("bench: two estimators are named %q", e.Name())
		}

		names[e.Name()] = true
	}

	names = map[string]bool{}

	for _, sc := range scenarios {
		if names[sc.Name] {
			return nil, fmt.Errorf("bench: two scenarios are named %q", sc.Name)
		}

		names[sc.Name] = true
	}

	rows := make([][]metrics.Row, len(scenarios))
	errs := make([]error, len(scenarios))
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))

	var wg sync.WaitGroup

	for i, sc := range scenarios {
		slots <- struct{}{}

		wg.Go(func() {
			defer func() { <-slots }()

			rows[i], errs[i] = runScenario(estimators, sc)
		})
	}

	wg.Wait()

	table := &metrics.Table{}

	for i, sc := range scenarios {
		if errs[i] != nil {
			return nil, fmt.Errorf("bench: scenario %q: %w", sc.Name, errs[i])
		}

		table.Rows = append(table.Rows, rows[i]...)
	}

	return table, nil
}

// runScenario generates one scenario and returns one row per estimator.
func runScenario(estimators []Estimator, sc Scenario) ([]metrics.Row, error) {
	c, err := sc.Generate()
	if err != nil {
		return nil, err
	}

	var (
		table metrics.Table
		truth = c.Truth()
	)

	for _, e := range estimators {
		report, err := scoreEstimator(e, c, truth)
		if err != nil {
			table.AddError(e.Name(), sc.Name, err)
		} else {
			table.Add(e.Name(), sc.Name, report)
		}
	}

	return table.Rows, nil
}

// scoreEstimator runs one estimator on one case and scores what it returns.
func scoreEstimator(e Estimator, c *Case, truth *metrics.Truth) (*metrics.Report, error) {
	estimate, err := e.Estimate(c)
	if err != nil {
		return nil, fmt.Errorf("estimate: %w", err)
	}

	if estimate == nil {
		return nil, errors.New("estimate: the estimator returned no estimate and no error")
	}

	report, err := metrics.Score(truth, estimate, metrics.Options{})
	if err != nil {
		return nil, fmt.Errorf("score: %w", err)
	}

	return report, nil
}
