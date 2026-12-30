package webdemo

import "fmt"

// Guard calls f and returns what it returns, or an error if f panics.
//
// It exists because a panic that leaves an exported function ends the Go
// program of a WebAssembly module, and with it every later call. It cannot help
// where recover cannot: running out of memory, a stack overflow and the other
// fatal errors of the runtime end the program, and so does a panic in another
// goroutine than the caller's.
func Guard[T any](f func() (T, error)) (out T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T

			out, err = zero, fmt.Errorf("webdemo: panic: %v", r)
		}
	}()

	return f()
}
