package deconvolve_test

import (
	"fmt"
	"log"

	deconvolve "github.com/cwbudde/algo-deconvolve"
	"github.com/cwbudde/algo-deconvolve/dereverb"
)

// A click in every half second of a dry recording: there is no room to remove.
func ExampleSplit() {
	const sampleRate = 48000

	recording := make([]float64, 4*sampleRate)
	for i := sampleRate / 4; i < len(recording); i += sampleRate / 2 {
		recording[i] = 0.5
	}

	amount := 0.7

	res, err := deconvolve.Split([][]float64{recording}, sampleRate, deconvolve.Options{
		Dereverb: dereverb.Options{Amount: &amount},
	})
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println("room:", res.Room.Status)
	fmt.Println("samples of the direct sound:", len(res.Direct))
	fmt.Println("direct path of the impulse response:", res.IR[0][res.PreDelay[0]])
	// Output:
	// room: no free decay
	// samples of the direct sound: 192000
	// direct path of the impulse response: 1
}
