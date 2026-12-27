package wire

import (
	"cmp"
	"strconv"
	"strings"
)

// IsDevVersion reports whether v is a development or non-semver version string.
func IsDevVersion(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || v == "devel" || strings.HasPrefix(v, "(devel)") {
		return true
	}
	_, _, ok := parseSemver(v)
	return !ok
}

// CompareSemver returns -1 when cur < latest, 0 when equal, and 1 when cur > latest.
// Unparseable versions return -2 to distinguish from equal.
func CompareSemver(cur, latest string) int {
	a, preA, okA := parseSemver(cur)
	b, preB, okB := parseSemver(latest)
	if !okA || !okB {
		return -2
	}
	for i := range 3 {
		if c := cmp.Compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return comparePrerelease(preA, preB)
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(pa), len(pb)) {
		if c := comparePreIdent(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(pa), len(pb))
}

func comparePreIdent(a, b string) int {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	numA, numB := errA == nil && na >= 0, errB == nil && nb >= 0
	if numA && numB {
		return cmp.Compare(na, nb)
	}
	if numA != numB {
		if numA {
			return -1
		}
		return 1
	}
	return cmp.Compare(a, b)
}

func parseSemver(v string) ([3]int, string, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	var pre string
	if before, after, ok := strings.Cut(v, "-"); ok {
		v, pre = before, after
	}
	if before, _, ok := strings.Cut(v, "+"); ok {
		v = before
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, "", false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, "", false
		}
		out[i] = n
	}
	return out, pre, true
}
