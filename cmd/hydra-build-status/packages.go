package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

//go:embed nix/*.nix
var nixFS embed.FS

// PackageItem represents one Nix package or NixOS test entry to verify.
type PackageItem struct {
	Name       string `json:"name"`
	Path       string `json:"path,omitempty"`
	System     string `json:"system,omitempty"`
	EvalFailed bool   `json:"evalFailed,omitempty"`
	IsTest     bool   `json:"isTest,omitempty"`
}

// Nix evaluation expressions live under cmd/hydra-build-status/nix/*.nix
// and are embedded into the binary via nixFS.

var (
	brokenTestContextRe = regexp.MustCompile(`while scanning nixosTests attr '([^']+)'`)
	brokenTestAllRe     = regexp.MustCompile(`while evaluating the attribute '(?:nixosTests\.)?([^']+)'\s*\n\s*at [^\n]*/nixos/tests/all-tests\.nix:`)
	brokenTestFileRe    = regexp.MustCompile(`(/nix/store/[^:\s'"]+/nixos/tests/[^:\s'"]+\.nix)`)
)

func extractBrokenTestAttr(stderr string) string {
	if m := brokenTestContextRe.FindStringSubmatch(stderr); len(m) >= 2 {
		return m[1]
	}
	if m := brokenTestAllRe.FindStringSubmatch(stderr); len(m) >= 2 {
		return m[1]
	}
	return ""
}

// isBrokenTestOwnedByTeam checks whether an uncatchable nixosTests eval failure
// likely belongs to the queried team, via matching package names or teams.<team>
// references inside the failing nixos/tests/*.nix file.
func isBrokenTestOwnedByTeam(team, brokenAttr, stderr string, teamPkgNames map[string]bool) bool {
	rootAttr := strings.Split(brokenAttr, ".")[0]
	if teamPkgNames[brokenAttr] || teamPkgNames[rootAttr] {
		return true
	}
	needle := "teams." + team
	for _, m := range brokenTestFileRe.FindAllStringSubmatch(stderr, -1) {
		path := m[1]
		if strings.HasSuffix(path, "/nixos/tests/all-tests.nix") {
			continue
		}
		if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), needle) {
			return true
		}
	}
	return false
}

func writeEmbeddedNixDir() (string, error) {
	tmpDir, err := os.MkdirTemp("", "hydra-build-status-nix-*")
	if err != nil {
		return "", fmt.Errorf("creating temp nix dir: %w", err)
	}
	entries, err := fs.ReadDir(nixFS, "nix")
	if err != nil {
		os.RemoveAll(tmpDir)
		return "", fmt.Errorf("reading embedded nix dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(nixFS, "nix/"+entry.Name())
		if err != nil {
			os.RemoveAll(tmpDir)
			return "", fmt.Errorf("reading embedded nix file %s: %w", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, entry.Name()), data, 0o600); err != nil {
			os.RemoveAll(tmpDir)
			return "", fmt.Errorf("writing temp nix file %s: %w", entry.Name(), err)
		}
	}
	return tmpDir, nil
}

func runNixEvalJSON(ctx context.Context, nixSem chan struct{}, scriptName, attr string, args []string, out any) (string, error) {
	if nixSem != nil {
		select {
		case nixSem <- struct{}{}:
			defer func() { <-nixSem }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	tmpDir, err := writeEmbeddedNixDir()
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	cmdArgs := append([]string{"eval", "--impure", "--json", "--file", filepath.Join(tmpDir, scriptName), attr}, args...)
	cmd := exec.CommandContext(ctx, "nix", cmdArgs...)
	var stderr strings.Builder
	cmd.Stderr = &stderr

	raw, err := cmd.Output()
	if err != nil {
		return stderr.String(), err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return stderr.String(), fmt.Errorf("parsing nix eval JSON: %w", err)
	}
	return stderr.String(), nil
}

// evaluateTeamPackages runs `nix eval` against source (URL or local nixpkgs path)
// and returns matching packages (and optionally chunked NixOS tests) + store paths.
func evaluateTeamPackages(ctx context.Context, source, team string, systems []string, showBroken, includeTests bool, nixSem chan struct{}) ([]PackageItem, error) {
	if len(systems) == 0 {
		return nil, nil
	}

	sysJSON, err := json.Marshal(systems)
	if err != nil {
		return nil, err
	}

	boolToNix := func(b bool) string {
		if b {
			return "true"
		}
		return "false"
	}

	var items []PackageItem
	stderr, err := runNixEvalJSON(ctx, nixSem, "team-packages.nix", "packages", []string{
		"--argstr", "source", source,
		"--argstr", "team", team,
		"--argstr", "systemsJson", string(sysJSON),
		"--arg", "showBroken", boolToNix(showBroken),
	}, &items)
	if err != nil {
		return nil, fmt.Errorf("nix eval failed for %s: %w\n%s", source, err, stderr)
	}

	if includeTests {
		teamPkgNames := make(map[string]bool, len(items))
		for _, item := range items {
			teamPkgNames[item.Name] = true
		}
		testItems, testErr := evaluateTeamTestsChunked(ctx, source, team, systems, showBroken, teamPkgNames, nixSem)
		if testErr != nil {
			fmt.Fprintf(os.Stderr, "[eval] warning: nixosTests discovery failed for %s: %v\n", source, testErr)
		} else {
			items = append(items, testItems...)
		}
	}

	return items, nil
}

// evaluateTeamTestsChunked evaluates pkgs.nixosTests in bounded top-level key chunks
// gated by nixSem so concurrent `nix eval` processes stay well within 16 GiB RAM runners.
func evaluateTeamTestsChunked(ctx context.Context, source, team string, systems []string, showBroken bool, teamPkgNames map[string]bool, nixSem chan struct{}) ([]PackageItem, error) {
	var allKeys []string
	stderr, err := runNixEvalJSON(ctx, nixSem, "list-test-keys.nix", "keys", []string{
		"--argstr", "source", source,
		"--argstr", "system", systems[0],
	}, &allKeys)
	if err != nil {
		return nil, fmt.Errorf("listing nixosTests keys: %w\n%s", err, stderr)
	}
	if len(allKeys) == 0 {
		return nil, nil
	}

	sysJSON, err := json.Marshal(systems)
	if err != nil {
		return nil, err
	}
	showBrokenNix := "false"
	if showBroken {
		showBrokenNix = "true"
	}

	const chunkSize = 40
	const maxSkipRetries = 10

	type chunkRange struct {
		start int
		end   int
	}
	var ranges []chunkRange
	for start := 0; start < len(allKeys); start += chunkSize {
		ranges = append(ranges, chunkRange{start: start, end: min(start+chunkSize, len(allKeys))})
	}

	chunkResults := make([][]PackageItem, len(ranges))
	var wg sync.WaitGroup
	for idx, r := range ranges {
		wg.Add(1)
		go func(slot int, start, end int) {
			defer wg.Done()
			chunk := allKeys[start:end]
			keysJSON, err := json.Marshal(chunk)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[eval] warning: marshaling nixosTests chunk [%d:%d] failed: %v\n", start, end, err)
				return
			}

			skipTests := []string{}
			var chunkItems []PackageItem
			var chunkErr error
			var brokenTeamTests []PackageItem

			for attempt := 0; attempt <= maxSkipRetries; attempt++ {
				skipJSON, _ := json.Marshal(skipTests)
				var errText string
				errText, chunkErr = runNixEvalJSON(ctx, nixSem, "team-tests-chunk.nix", "tests", []string{
					"--argstr", "source", source,
					"--argstr", "team", team,
					"--argstr", "systemsJson", string(sysJSON),
					"--arg", "showBroken", showBrokenNix,
					"--argstr", "keysJson", string(keysJSON),
					"--argstr", "skipTestsJson", string(skipJSON),
				}, &chunkItems)
				if chunkErr == nil {
					break
				}
				if brokenAttr := extractBrokenTestAttr(errText); brokenAttr != "" && !slices.Contains(skipTests, brokenAttr) {
					if isBrokenTestOwnedByTeam(team, brokenAttr, errText, teamPkgNames) {
						fmt.Fprintf(os.Stderr, "[eval] nixosTests.%s belongs to team %s and failed eval; recording Eval failed\n", brokenAttr, team)
						for _, sys := range systems {
							brokenTeamTests = append(brokenTeamTests, PackageItem{
								Name:       "nixosTests." + brokenAttr,
								System:     sys,
								EvalFailed: true,
								IsTest:     true,
							})
						}
					} else {
						fmt.Fprintf(os.Stderr, "[eval] skipping unrelated broken nixosTests.%s in %s and retrying chunk [%d:%d]\n", brokenAttr, source, start, end)
					}
					skipTests = append(skipTests, brokenAttr)
					continue
				}
				fmt.Fprintf(os.Stderr, "[eval] warning: skipping nixosTests chunk [%d:%d] in %s: %v\n%s\n", start, end, source, chunkErr, errText)
				chunkItems = nil
				break
			}

			combined := make([]PackageItem, 0, len(brokenTeamTests)+len(chunkItems))
			combined = append(combined, brokenTeamTests...)
			combined = append(combined, chunkItems...)
			chunkResults[slot] = combined
		}(idx, r.start, r.end)
	}
	wg.Wait()

	var allTests []PackageItem
	for _, part := range chunkResults {
		allTests = append(allTests, part...)
	}

	return allTests, nil
}

// loadPackagesFile reads JSON package specs in any supported format:
//   - ["pkg1", "pkg2"]
//   - [{"name": "pkg1", "path": "/nix/store/...", "system": "x86_64-linux"}]
//   - {"packages": [...]}
//   - {"pkg1": "/nix/store/..."}
func loadPackagesFile(filePath string) ([]PackageItem, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", filePath, err)
	}

	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", filePath, err)
	}

	if m, ok := raw.(map[string]any); ok {
		if inner, hasPkgs := m["packages"]; hasPkgs {
			raw = inner
		}
	}

	var items []PackageItem
	switch v := raw.(type) {
	case []any:
		for _, elem := range v {
			switch e := elem.(type) {
			case string:
				if e != "" {
					items = append(items, PackageItem{Name: e})
				}
			case map[string]any:
				item := PackageItem{
					Name:   firstString(e, "name", "pname", "attr"),
					Path:   firstString(e, "path", "storePath", "out", "outPath"),
					System: firstString(e, "system", "platform"),
				}
				if item.Name != "" {
					items = append(items, item)
				}
			}
		}
	case map[string]any:
		for name, val := range v {
			switch typed := val.(type) {
			case string:
				items = append(items, PackageItem{Name: name, Path: typed})
			case map[string]any:
				items = append(items, PackageItem{
					Name:   name,
					Path:   firstString(typed, "path", "storePath", "out", "outPath"),
					System: firstString(typed, "system", "platform"),
				})
			}
		}
	default:
		return nil, fmt.Errorf("unsupported packages JSON format in %s", filePath)
	}

	return items, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// packagesForPlatform deduplicates JSON file entries for a target platform,
// keeping store paths only when their system matches (or is unspecified).
func packagesForPlatform(items []PackageItem, platform string) []PackageItem {
	byName := make(map[string]PackageItem, len(items))
	var order []string

	for _, item := range items {
		if existing, seen := byName[item.Name]; !seen {
			order = append(order, item.Name)
			if item.System != "" && item.System != platform {
				byName[item.Name] = PackageItem{Name: item.Name}
			} else {
				byName[item.Name] = item
			}
		} else if item.System == platform && item.Path != "" {
			existing.Path = item.Path
			existing.System = item.System
			byName[item.Name] = existing
		}
	}

	result := make([]PackageItem, 0, len(order))
	for _, name := range order {
		result = append(result, byName[name])
	}
	return result
}
