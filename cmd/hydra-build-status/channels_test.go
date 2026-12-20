package main

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestResolveChannelsAutoDiscovery(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/project/nixos":
			_, _ = w.Write([]byte(`{"jobsets":["unstable","release-27.05","release-27.05-small","release-26.11","release-26.05","release-25.11"]}`))
		case "/jobset/nixos/release-27.05":
			_, _ = w.Write([]byte(`{"enabled":3,"visible":true}`))
		case "/jobset/nixos/release-26.11":
			_, _ = w.Write([]byte(`{"enabled":1,"visible":true}`))
		case "/jobset/nixos/release-26.05":
			_, _ = w.Write([]byte(`{"enabled":0,"visible":false}`))
		case "/jobset/nixos/release-25.11":
			_, _ = w.Write([]byte(`{"enabled":0,"visible":false}`))
		case "/jobset/nixpkgs/release-27.05":
			_, _ = w.Write([]byte(`{"enabled":1,"visible":true}`))
		case "/jobset/nixpkgs/release-26.11":
			w.WriteHeader(http.StatusNotFound)
		case "/jobset/nixpkgs/nixpkgs-26.11-darwin":
			_, _ = w.Write([]byte(`{"enabled":1,"visible":true}`))
		case "/nixos-27.05/nixexprs.tar.xz",
			"/nixpkgs-27.05/nixexprs.tar.xz",
			"/nixos-26.11/nixexprs.tar.xz",
			"/nixpkgs-26.11-darwin/nixexprs.tar.xz":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	targets, err := resolveChannels(context.Background(), srv.Client(), srv.URL, srv.URL, "test-ua", nil, false)
	if err != nil {
		t.Fatalf("resolveChannels failed: %v", err)
	}

	gotNames := make([]string, len(targets))
	for i, tgt := range targets {
		gotNames[i] = tgt.Name
	}
	wantNames := []string{"master", "nixos-unstable", "nixos-27.05", "nixos-26.11"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("discovered channels = %v, want %v", gotNames, wantNames)
	}

	if got := targets[2].Routes["aarch64-darwin"].ChannelName; got != "nixpkgs-27.05" {
		t.Fatalf("27.05 darwin channel = %q, want nixpkgs-27.05", got)
	}
	if got := targets[3].Routes["aarch64-darwin"].ChannelName; got != "nixpkgs-26.11-darwin" {
		t.Fatalf("26.11 darwin channel = %q, want nixpkgs-26.11-darwin", got)
	}
}

func TestSortChannelsOrder(t *testing.T) {
	seen := map[string]bool{
		"nixos-26.05":    true,
		"nixos-unstable": true,
		"nixos-27.05":    true,
		"master":         true,
		"nixos-26.11":    true,
	}
	got := sortChannels(seen)
	want := []string{"master", "nixos-unstable", "nixos-27.05", "nixos-26.11", "nixos-26.05"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sortChannels = %v, want %v", got, want)
	}
}

func TestHydraJobTarget(t *testing.T) {
	nixosRoute := PlatformRoute{HydraProject: "nixos", HydraJobset: "unstable", JobPrefix: "nixpkgs."}
	nixpkgsRoute := PlatformRoute{HydraProject: "nixpkgs", HydraJobset: "unstable", JobPrefix: ""}

	if prefix, attr, ok := hydraJobTarget(nixosRoute, PackageItem{Name: "lemmy"}); !ok || prefix != "nixpkgs." || attr != "lemmy" {
		t.Fatalf("pkg on nixos route = (%q, %q, %v), want (nixpkgs., lemmy, true)", prefix, attr, ok)
	}
	if prefix, attr, ok := hydraJobTarget(nixosRoute, PackageItem{Name: "nixosTests.taler.basic", IsTest: true}); !ok || prefix != "nixos.tests." || attr != "taler.basic" {
		t.Fatalf("test on nixos route = (%q, %q, %v), want (nixos.tests., taler.basic, true)", prefix, attr, ok)
	}
	if _, _, ok := hydraJobTarget(nixpkgsRoute, PackageItem{Name: "nixosTests.lemmy", IsTest: true}); ok {
		t.Fatal("expected nixosTests item to be skipped on nixpkgs route")
	}
}

func TestExtractBrokenTestAttr(t *testing.T) {
	stderrContext := `error:
       … while calling the 'tryEval' builtin
       … while scanning nixosTests attr 'foo.bar'
       error: function 'anonymous lambda' called without required argument 'lib'`
	if got := extractBrokenTestAttr(stderrContext); got != "foo.bar" {
		t.Fatalf("extractBrokenTestAttr(context) = %q, want foo.bar", got)
	}

	stderrTruncated := `error:
       … while evaluating the attribute 'gitea'
         at /nix/store/zjixby1hadlbh0lw8qs57x633c14asb5-source/nixos/tests/all-tests.nix:664:3:
       error: function 'anonymous lambda' called without required argument 'lib'`
	if got := extractBrokenTestAttr(stderrTruncated); got != "gitea" {
		t.Fatalf("extractBrokenTestAttr(all-tests) = %q, want gitea", got)
	}

	if !isBrokenTestOwnedByTeam("ngi", "lemmy", "", map[string]bool{"lemmy": true}) {
		t.Fatal("expected lemmy to match team pkg set")
	}
	if isBrokenTestOwnedByTeam("ngi", "gitea", "", map[string]bool{"lemmy": true}) {
		t.Fatal("expected gitea not to match ngi team pkg set")
	}
}

func TestNixExprParse(t *testing.T) {
	nixBin, err := exec.LookPath("nix-instantiate")
	if err != nil {
		t.Skip("nix-instantiate not on PATH")
	}
	entries, err := fs.ReadDir(nixFS, "nix")
	if err != nil {
		t.Fatalf("ReadDir(nixFS): %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("expected embedded .nix files in nixFS")
	}
	for _, entry := range entries {
		path := filepath.Join("nix", entry.Name())
		out, err := exec.Command(nixBin, "--parse", path).CombinedOutput()
		if err != nil {
			t.Fatalf("%s parse failed: %v\n%s", path, err, string(out))
		}
	}
}

func TestHydraRetryRecoveryAndNoCircuitBreakerLockout(t *testing.T) {
	counts := make(map[string]int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counts[r.URL.Path]++
		n := counts[r.URL.Path]
		switch r.URL.Path {
		case "/job/nixpkgs/unstable/pkg1.x86_64-linux/all":
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if n == 2 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`<img class="build-status" alt="Succeeded" />`))
		case "/job/nixpkgs/unstable/badpkg.x86_64-linux/all":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/job/nixpkgs/unstable/pkg2.x86_64-linux/all":
			_, _ = w.Write([]byte(`<img class="build-status" alt="Succeeded" />`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h := newHydraClient(srv.URL, "test-ua", 2*time.Millisecond)
	h.baseBackoff = 5 * time.Millisecond
	h.maxBackoff = 20 * time.Millisecond
	h.maxInterval = 15 * time.Millisecond
	h.jitterMax = 2 * time.Millisecond
	h.maxAttempts = 4

	ctx := context.Background()
	if st, _ := h.QueryBuildStatus(ctx, "nixpkgs", "unstable", "", "pkg1", "x86_64-linux"); st != "Succeeded" {
		t.Fatalf("pkg1 status = %q, want Succeeded after transient 503/502 retries", st)
	}
	if st, _ := h.QueryBuildStatus(ctx, "nixpkgs", "unstable", "", "badpkg", "x86_64-linux"); st != "Hydra Error (Throttled)" {
		t.Fatalf("badpkg status = %q, want Hydra Error (Throttled)", st)
	}
	if got := counts["/job/nixpkgs/unstable/badpkg.x86_64-linux/all"]; got != 4 {
		t.Fatalf("badpkg attempt count = %d, want 4", got)
	}
	if st, _ := h.QueryBuildStatus(ctx, "nixpkgs", "unstable", "", "pkg2", "x86_64-linux"); st != "Succeeded" {
		t.Fatalf("pkg2 status = %q, want Succeeded (must not permanently open circuit breaker)", st)
	}
}

func TestHydraStrictJobTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	h := newHydraClient(srv.URL, "test-ua", 0)
	h.baseBackoff = 5 * time.Second
	h.maxBackoff = 30 * time.Second
	h.jitterMax = 0
	h.maxAttempts = 6

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	cfg := Config{
		HydraURL: srv.URL,
		NoCache:  true,
	}
	route := PlatformRoute{
		HydraProject: "nixpkgs",
		HydraJobset:  "unstable",
		JobPrefix:    "",
	}
	start := time.Now()
	entries := checkTarget(ctx, cfg, nil, h, "master", "x86_64-linux", route, []PackageItem{
		{Name: "slowpkg1", System: "x86_64-linux"},
		{Name: "slowpkg2", System: "x86_64-linux"},
	})
	elapsed := time.Since(start)
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2 complete entries", len(entries))
	}
	for _, e := range entries {
		if e.Status != "Hydra Error (Throttled)" {
			t.Fatalf("%s status = %q, want Hydra Error (Throttled)", e.Package, e.Status)
		}
	}
	if elapsed > time.Second {
		t.Fatalf("checkTarget took %s despite 40ms context deadline", elapsed)
	}
}
