package main

import "testing"

var routeSink path

func BenchmarkRoute(b *testing.B) {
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
						routeSink = route(write, s.n, min, max, ceil)
					}
				})
			}
		}
	}
}
