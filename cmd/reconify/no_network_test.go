package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Reconify documents that it makes no network calls at runtime, which is what
// lets the container image run with `--network none`. The `net` package itself
// is linked in through dependencies (flag and UUID helpers), so this guard
// rejects any package in the build that imports a client or server stack,
// which would make a network call easy to add by accident. The container smoke
// test in CI checks the runtime side.
var forbiddenNetworkPackages = []string{
	"crypto/tls",
	"net/http",
	"net/rpc",
	"net/smtp",
}

// auditedNetworkImporters lists packages outside the standard library that
// import a forbidden package without making network calls. Each entry records
// why; review it again when the dependency is upgraded.
var auditedNetworkImporters = map[string]string{
	// sheet.go calls http.DetectContentType to sniff picture bytes when a
	// workbook is written. It never opens a connection.
	"github.com/xuri/excelize/v2": "net/http: DetectContentType only",
}

func TestBinaryDoesNotLinkNetworkClients(t *testing.T) {
	// #nosec G204 -- fixed go command over this package.
	out, err := exec.Command("go", "list", "-deps",
		"-f", "{{if not .Standard}}{{.ImportPath}} {{join .Imports \" \"}}{{end}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	forbidden := make(map[string]bool, len(forbiddenNetworkPackages))
	for _, pkg := range forbiddenNetworkPackages {
		forbidden[pkg] = true
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		importer := fields[0]
		for _, imported := range fields[1:] {
			if !forbidden[imported] {
				continue
			}
			if _, ok := auditedNetworkImporters[importer]; ok {
				continue
			}
			t.Errorf("%s imports %s; the CLI must not make network calls at runtime. If this import makes no network call, audit it and add it to auditedNetworkImporters with the reason.", importer, imported)
		}
	}
}
