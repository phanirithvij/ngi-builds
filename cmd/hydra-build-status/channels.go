package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// PlatformRoute maps one (channel, architecture) pair to its Hydra jobset
// and matching channels.nixos.org channel for store-paths.xz lookups.
type PlatformRoute struct {
	HydraProject string
	HydraJobset  string
	JobPrefix    string // "nixpkgs." for nixos/* jobsets, "" for nixpkgs/*
	ChannelName  string // e.g. "nixos-26.11" -> channels.nixos.org/<name>/store-paths.xz
	EvalURL      string // Nixpkgs tarball URL for team evaluation
	CheckEOL     bool   // Skip cleanly when Hydra marks the jobset disabled/hidden
}

// ChannelTarget defines a release stream and its supported architectures
// (excluding x86_64-darwin everywhere; tracking x86_64-linux, aarch64-linux, aarch64-darwin).
type ChannelTarget struct {
	Name   string
	Routes map[string]PlatformRoute
}

var defaultPlatforms = []string{"x86_64-linux", "aarch64-linux", "aarch64-darwin"}

var releaseJobsetPattern = regexp.MustCompile(`^release-(\d{2})\.(\d{2})$`)

func masterTarget() ChannelTarget {
	const masterTarball = "https://github.com/NixOS/nixpkgs/archive/master.tar.gz"
	return ChannelTarget{
		Name: "master",
		Routes: map[string]PlatformRoute{
			"x86_64-linux": {
				HydraProject: "nixpkgs",
				HydraJobset:  "unstable",
				ChannelName:  "nixpkgs-unstable",
				EvalURL:      masterTarball,
			},
			"aarch64-linux": {
				HydraProject: "nixpkgs",
				HydraJobset:  "unstable",
				ChannelName:  "nixpkgs-unstable",
				EvalURL:      masterTarball,
			},
			"aarch64-darwin": {
				HydraProject: "nixpkgs",
				HydraJobset:  "unstable",
				ChannelName:  "nixpkgs-unstable",
				EvalURL:      masterTarball,
			},
		},
	}
}

func nixosUnstableTarget(channelsURL string) ChannelTarget {
	base := strings.TrimRight(channelsURL, "/")
	evalURL := base + "/nixos-unstable/nixexprs.tar.xz"
	return ChannelTarget{
		Name: "nixos-unstable",
		Routes: map[string]PlatformRoute{
			"x86_64-linux": {
				HydraProject: "nixos",
				HydraJobset:  "unstable",
				JobPrefix:    "nixpkgs.",
				ChannelName:  "nixos-unstable",
				EvalURL:      evalURL,
			},
			"aarch64-linux": {
				HydraProject: "nixos",
				HydraJobset:  "unstable",
				JobPrefix:    "nixpkgs.",
				ChannelName:  "nixos-unstable",
				EvalURL:      evalURL,
			},
		},
	}
}

// parseReleaseVersion extracts YY.MM into a comparable integer YY*100 + MM (e.g. "26.11" -> 2611).
func parseReleaseVersion(ver string) (int, bool) {
	parts := strings.Split(ver, ".")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, false
	}
	yy, err1 := strconv.Atoi(parts[0])
	mm, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return yy*100 + mm, true
}

func hydraGetJSON(ctx context.Context, client *http.Client, url, userAgent string, dst any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return resp.StatusCode, err
	}
	return resp.StatusCode, nil
}

func urlExists(ctx context.Context, client *http.Client, rawURL, userAgent string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

type hydraProjectMeta struct {
	Jobsets []string `json:"jobsets"`
}

// hydraJobsetMeta captures the fields Hydra returns for a jobset JSON query.
type hydraJobsetMeta struct {
	Enabled int  `json:"enabled"`
	Visible bool `json:"visible"`
}

// isJobsetActive checks Hydra's jobset metadata so retired branches
// are skipped automatically once Hydra disables or hides them.
func isJobsetActive(ctx context.Context, client *http.Client, hydraURL, project, jobset, userAgent string) (bool, string) {
	url := fmt.Sprintf("%s/jobset/%s/%s", strings.TrimRight(hydraURL, "/"), project, jobset)
	var meta hydraJobsetMeta
	status, err := hydraGetJSON(ctx, client, url, userAgent, &meta)
	if err != nil {
		return true, "" // Transient error: keep active rather than dropping live routes silently
	}
	if status == http.StatusNotFound {
		return false, "jobset not found (404)"
	}
	if status != http.StatusOK {
		return true, ""
	}
	if !meta.Visible {
		return false, "jobset hidden on Hydra (EOL)"
	}
	if meta.Enabled == 0 {
		return false, "jobset disabled on Hydra (EOL)"
	}
	return true, ""
}

// isJobsetStrictActive requires a verified 200 OK with visible=true and enabled!=0.
func isJobsetStrictActive(ctx context.Context, client *http.Client, hydraURL, project, jobset, userAgent string) bool {
	url := fmt.Sprintf("%s/jobset/%s/%s", strings.TrimRight(hydraURL, "/"), project, jobset)
	var meta hydraJobsetMeta
	status, err := hydraGetJSON(ctx, client, url, userAgent, &meta)
	return err == nil && status == http.StatusOK && meta.Visible && meta.Enabled != 0
}

func buildReleaseTarget(ctx context.Context, client *http.Client, hydraURL, channelsURL, userAgent, ver string) ChannelTarget {
	base := strings.TrimRight(channelsURL, "/")
	linuxCh := "nixos-" + ver
	linuxEval := base + "/" + linuxCh + "/nixexprs.tar.xz"

	routes := map[string]PlatformRoute{
		"x86_64-linux": {
			HydraProject: "nixos",
			HydraJobset:  "release-" + ver,
			JobPrefix:    "nixpkgs.",
			ChannelName:  linuxCh,
			EvalURL:      linuxEval,
			CheckEOL:     true,
		},
		"aarch64-linux": {
			HydraProject: "nixos",
			HydraJobset:  "release-" + ver,
			JobPrefix:    "nixpkgs.",
			ChannelName:  linuxCh,
			EvalURL:      linuxEval,
			CheckEOL:     true,
		},
	}

	// Detect Darwin channel naming: nixpkgs/release-YY.MM (26.11+) or legacy nixpkgs/nixpkgs-YY.MM-darwin.
	darwinCandidates := []struct {
		jobset  string
		channel string
	}{
		{jobset: "release-" + ver, channel: "nixpkgs-" + ver},
		{jobset: "nixpkgs-" + ver + "-darwin", channel: "nixpkgs-" + ver + "-darwin"},
	}
	for _, cand := range darwinCandidates {
		evalURL := base + "/" + cand.channel + "/nixexprs.tar.xz"
		if isJobsetStrictActive(ctx, client, hydraURL, "nixpkgs", cand.jobset, userAgent) && urlExists(ctx, client, evalURL, userAgent) {
			routes["aarch64-darwin"] = PlatformRoute{
				HydraProject: "nixpkgs",
				HydraJobset:  cand.jobset,
				ChannelName:  cand.channel,
				EvalURL:      evalURL,
				CheckEOL:     true,
			}
			break
		}
	}

	return ChannelTarget{
		Name:   linuxCh,
		Routes: routes,
	}
}

// discoverActiveReleases queries Hydra's nixos project for active release-YY.MM jobsets
// whose channels.nixos.org tarballs are already published.
func discoverActiveReleases(ctx context.Context, client *http.Client, hydraURL, channelsURL, userAgent string, verbose bool) ([]ChannelTarget, error) {
	projectURL := strings.TrimRight(hydraURL, "/") + "/project/nixos"
	var proj hydraProjectMeta
	status, err := hydraGetJSON(ctx, client, projectURL, userAgent, &proj)
	if err != nil {
		return nil, fmt.Errorf("fetching Hydra nixos project for channel discovery: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("fetching Hydra nixos project returned HTTP %d", status)
	}

	type releaseCandidate struct {
		ver string
		num int
	}
	var candidates []releaseCandidate
	for _, js := range proj.Jobsets {
		m := releaseJobsetPattern.FindStringSubmatch(js)
		if m == nil {
			continue
		}
		ver := m[1] + "." + m[2]
		if num, ok := parseReleaseVersion(ver); ok {
			candidates = append(candidates, releaseCandidate{ver: ver, num: num})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].num > candidates[j].num
	})

	base := strings.TrimRight(channelsURL, "/")
	var discovered []ChannelTarget
	inactiveStreak := 0
	for i, cand := range candidates {
		if i >= 8 {
			break
		}
		jobset := "release-" + cand.ver
		if !isJobsetStrictActive(ctx, client, hydraURL, "nixos", jobset, userAgent) {
			inactiveStreak++
			if inactiveStreak >= 2 {
				break
			}
			continue
		}
		inactiveStreak = 0

		evalURL := base + "/nixos-" + cand.ver + "/nixexprs.tar.xz"
		if !urlExists(ctx, client, evalURL, userAgent) {
			if verbose {
				fmt.Fprintf(os.Stderr, "[channels] skipping nixos-%s: channel tarball not yet published\n", cand.ver)
			}
			continue
		}

		discovered = append(discovered, buildReleaseTarget(ctx, client, hydraURL, channelsURL, userAgent, cand.ver))
	}

	return discovered, nil
}

// resolveChannels builds ChannelTargets for --channels (empty or "auto" discovers active releases).
func resolveChannels(ctx context.Context, client *http.Client, hydraURL, channelsURL, userAgent string, wanted []string, verbose bool) ([]ChannelTarget, error) {
	if len(wanted) == 0 {
		wanted = []string{"master", "nixos-unstable", "auto"}
	}

	var result []ChannelTarget
	seen := make(map[string]bool)
	appendUnique := func(t ChannelTarget) {
		if !seen[t.Name] {
			seen[t.Name] = true
			result = append(result, t)
		}
	}

	for _, name := range wanted {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		switch {
		case name == "master":
			appendUnique(masterTarget())
		case name == "nixos-unstable":
			appendUnique(nixosUnstableTarget(channelsURL))
		case name == "auto":
			releases, err := discoverActiveReleases(ctx, client, hydraURL, channelsURL, userAgent, verbose)
			if err != nil {
				return nil, err
			}
			for _, rel := range releases {
				appendUnique(rel)
			}
		case strings.HasPrefix(name, "nixos-"):
			ver := strings.TrimPrefix(name, "nixos-")
			if _, ok := parseReleaseVersion(ver); !ok {
				return nil, fmt.Errorf("invalid release channel %q (expected nixos-YY.MM)", name)
			}
			appendUnique(buildReleaseTarget(ctx, client, hydraURL, channelsURL, userAgent, ver))
		default:
			return nil, fmt.Errorf("unknown channel %q (expected master, nixos-unstable, auto, or nixos-YY.MM)", name)
		}
	}

	if slices.Contains(wanted, "auto") && verbose {
		names := make([]string, 0, len(result))
		for _, ch := range result {
			names = append(names, ch.Name)
		}
		fmt.Fprintf(os.Stderr, "[channels] active streams: %s\n", strings.Join(names, ", "))
	}

	return result, nil
}
