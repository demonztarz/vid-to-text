package img

import (
	"runtime"
	"sync"
)

// Workers is the number of goroutines used by parallel helpers.
var Workers = runtime.NumCPU()

// ParallelFor runs f(i) for i in [0,n) across Workers goroutines.
func ParallelFor(n int, f func(i int)) {
	w := Workers
	if w < 1 {
		w = 1
	}
	if n < 2*w || w == 1 {
		for i := 0; i < n; i++ {
			f(i)
		}
		return
	}
	var wg sync.WaitGroup
	chunk := (n + w - 1) / w
	for s := 0; s < n; s += chunk {
		e := min(n, s+chunk)
		wg.Add(1)
		go func(s, e int) {
			defer wg.Done()
			for i := s; i < e; i++ {
				f(i)
			}
		}(s, e)
	}
	wg.Wait()
}

func parallelRows(h int, f func(y int)) { ParallelFor(h, f) }
func parallelCols(w int, f func(x int)) { ParallelFor(w, f) }
