package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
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
