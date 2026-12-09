package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The client must not depend on the server package, which does not build on Darwin.
func TestClientDoesNotImportLocal(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	out, err := exec.Command(goBin, "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		if dep == "fs-relay/internal/local" {
			t.Fatalf("fs-relay-bind depends on %s", dep)
		}
	}
}
