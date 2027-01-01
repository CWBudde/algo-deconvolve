package wpe

import (
	"fmt"
	"slices"

	"github.com/cwbudde/algo-dsp/dsp/separate"
)

// This file holds the source model of Subtract that weights can be worked out from in
// place of the power of each frame: a spectrogram of low rank.

const (
	// modelUpdates is the number of updates of the factors. It stops them long before they
	// settle: see the package comment.
	modelUpdates = 15
	// modelFloor is the least power that the model tells from none, for a signal with a peak
	// of 0.5 to 1. Rounding to 24 bits leaves more than 1e8 times as much in a
	// bin.
	modelFloor = 1e-20
	// maxModelValues bounds the memory of the model: values of 8 bytes, 2 GiB.
	maxModelValues = 1 << 28
)

// lowRank is a model of a power spectrogram as the product of a dictionary of spectra and
// their activations over the frames.
type lowRank struct{ components int }

// modelValues returns the number of values that are held for the model of a spectrogram:
// the spectrogram and, in separate.NMF, three matrices of its size, two of the size of the
// dictionary, the dictionary and the activations.
func modelValues(components, frames, bins int) float64 {
	return 4*float64(frames)*float64(bins) + float64(components)*(3*float64(bins)+float64(frames))
}

// fit replaces power, one row per frame with one value per bin, by its model W·H of the
// least Itakura-Saito divergence that the updates reach. A model with more components than
// frames or bins is none, so there are at most as many as of either.
//
// The dictionary starts from as many frames of the recording, spread evenly over it, and
// not from random spectra, which takes fewer updates. The activations start at random, from
// the fixed seed of separate.NMF.
func (m lowRank) fit(power [][]float64) error {
	frames, bins := len(power), len(power[0])
	components := min(m.components, frames, bins)

	nmf, err := separate.NewNMF(components, separate.WithBeta(separate.BetaIS), separate.WithMaxIterations(modelUpdates),
		separate.WithTolerance(0), separate.WithFloor(modelFloor))
	if err != nil {
		return fmt.Errorf("source model: %w", err)
	}

	dictionary, activations := make([][]float64, components), make([][]float64, components)
	for i := range dictionary {
		dictionary[i], activations[i] = slices.Clone(power[(2*i+1)*frames/(2*components)]), make([]float64, frames)

		// The updates are products, so a value of 0 would stay 0.
		for k := range dictionary[i] {
			dictionary[i][k] += modelFloor
		}
	}

	_, err = nmf.FitInto(dictionary, activations, power, separate.DictionaryInitial, separate.ActivationsRandom)
	if err == nil {
		err = separate.ReconstructInto(power, dictionary, activations)
	}

	if err != nil {
		return fmt.Errorf("source model: %w", err)
	}

	return nil
}
