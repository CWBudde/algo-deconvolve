package informed_test

import (
	"fmt"
	"log"

	"github.com/cwbudde/algo-deconvolve/informed"
)

// A recording that holds a dry signal a quarter of a second late and at half its level, with one
// reflection.
func ExampleEstimate() {
	const sampleRate = 16000

	// Clicks, which excite all frequencies, at times that do not repeat.
	dry := make([]float64, 2*sampleRate)
	for _, i := range []int{1000, 6000, 14000, 19000, 27500} {
		dry[i] = 0.5
	}

	recording := make([]float64, 3*sampleRate)
	for i, v := range dry {
		recording[i+4000] += 0.5 * v
		recording[i+4000+320] += 0.5 * 0.3 * v
	}

	res, err := informed.Estimate([][]float64{recording}, dry, sampleRate, informed.Options{LengthSeconds: 0.5})
	if err != nil {
		log.Fatal(err)
	}

	direct := res.PreDelay[0]

	fmt.Printf("delay: %.2f s\n", float64(res.Offset+direct)/sampleRate)
	fmt.Printf("level: %.2f\n", res.Level)
	fmt.Printf("direct path: %.2f, 20 ms later: %.2f\n", res.IR[0][direct], res.IR[0][direct+320])
	fmt.Printf("explained: %.2f\n", res.Explained[0])
	// Output:
	// delay: 0.25 s
	// level: 0.50
	// direct path: 1.00, 20 ms later: 0.30
	// explained: 1.00
}
