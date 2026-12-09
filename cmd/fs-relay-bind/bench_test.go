package main

import "testing"

var routeSink path

// BenchmarkRouteSpread times route over eight sizes per iteration (see
// routeSpread). Its numbers are per eight calls, so compare it only with a
// run of the same benchmark, never with the old one-call BenchmarkRoute.
func BenchmarkRouteSpread(b *testing.B) {
	const (
		min = 128 << 10
		max = 1 << 20
	)
	sizes := []struct {
		name string
		n    int
	}{{"below", min - 1}, {"inside", 512 << 10}, {"above", max + 1}}
	for _, ceil := range []int{1 << 20, 0} {
		for _, write := range []bool{false, true} {
			for _, s := range sizes {
				name := s.name
				if write {
					name += "/write"
				} else {
					name += "/read"
				}
				if ceil == 0 {
					name += "/nosplice"
				} else {
					name += "/splice"
				}
				b.Run(name, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						routeSink = routeSpread(write, s.n, min, max, ceil)
					}
				})
			}
		}
	}
}

// routeSpread calls route over eight sizes on the same side of the raw
// window as n, so the timing measures route and not where one call happens
// to sit in the loop.
func routeSpread(write bool, n, min, max, ceil int) path {
	step := -1
	if n > max {
		step = 1
	}
	var p path
	for d := 0; d < 8; d++ {
		p ^= route(write, n+d*step, min, max, ceil)
	}
	return p
}
