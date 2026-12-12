package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Reconify documents that it makes no network calls at runtime, which is what
// lets the container image run with `--network none`. The `net` package itself
// is linked in through dependencies (flag and UUID helpers), so this guard
// rejects the client and server stacks that would make a network call easy to
// add by accident. The container smoke test in CI checks the runtime side.
var forbiddenNetworkPackages = []string{
	"crypto/tls",
	"net/http",
	"net/rpc",
	"net/smtp",
}

func TestBinaryDoesNotLinkNetworkClients(t *testing.T) {
	// #nosec G204 -- fixed go command over this package.
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	deps := make(map[string]bool)
	for _, pkg := range strings.Fields(string(out)) {
		deps[pkg] = true
	}
	for _, pkg := range forbiddenNetworkPackages {
		if deps[pkg] {
			t.Errorf("reconify links %s; the CLI must not make network calls at runtime (find the importer with `go list -deps -f '{{.ImportPath}}: {{.Imports}}' ./cmd/reconify`)", pkg)
		}
	}
}
