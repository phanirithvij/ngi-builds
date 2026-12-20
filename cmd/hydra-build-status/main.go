package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const defaultUserAgent = "ngi-builds (+https://github.com/phanirithvij/ngi-builds)"

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

type Config struct {
	Team          string
	File          string
	Channels      []string
	Platforms     []string
	FailedOnly    bool
	ShowBroken    bool
	AllowFailures bool
	Project       string
	Jobset        string
	JobPrefix     string
	UserAgent     string
	ChannelsURL   string
	CacheURL      string
	HydraURL      string
	NoCache       bool
	CacheOnly     bool
	Workers       int
	EvalWorkers   int
	HydraInterval time.Duration
	JobTimeout    time.Duration
	Format        string
	HTMLOut       string
	JSONOut       string
	Title         string
	Verbose       bool
	SourceMap     map[string]string
}

type CheckEntry struct {
	Channel  string `json:"channel"`
	Platform string `json:"platform"`
	Package  string `json:"package"`
	Status   string `json:"status"`
	URL      string `json:"url"`
	OK       bool   `json:"ok"`
}

func splitCSV(raw string, dropX86Darwin bool) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if dropX86Darwin && part == "x86_64-darwin" {
			continue // x86_64-darwin is ignored everywhere.
		}
		if !slices.Contains(out, part) {
			out = append(out, part)
		}
	}
	return out
}

func parseSourceOverrides(entries []string) map[string]string {
	m := make(map[string]string, len(entries))
	for _, entry := range entries {
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			m[parts[0]] = parts[1]
		}
	}
	return m
}

func writeJSONFile(outPath string, entries []CheckEntry) error {
	if dir := filepath.Dir(outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(entries)
}

func parseFlags() Config {
	var (
		teamFlag          string
		fileFlag          string
		fileShort         string
		channelsFlag      string
		platformsFlag     string
		platformsShort    string
		failedOnly        bool
		failedOnlyShort   bool
		showBroken        bool
		allowFailures     bool
		projectFlag       string
		jobsetFlag        string
		jobPrefixFlag     string
		userAgentFlag     string
		channelsURLFlag   string
		cacheURLFlag      string
		hydraURLFlag      string
		noCacheFlag       bool
		cacheOnlyFlag     bool
		workersFlag       int
		evalWorkersFlag   int
		hydraIntervalFlag time.Duration
		jobTimeoutFlag    time.Duration
		formatFlag        string
		htmlOutFlag       string
		jsonOutFlag       string
		titleFlag         string
		verboseFlag       bool
		verboseShort      bool
		sources           stringListFlag
	)

	flag.StringVar(&teamFlag, "team", "", "Nixpkgs maintainers team name to evaluate across channels (e.g. ngi)")
	flag.StringVar(&fileFlag, "file", "", "Path to pre-generated packages JSON file")
	flag.StringVar(&fileShort, "f", "", "Path to packages JSON file (shorthand)")

	flag.StringVar(&channelsFlag, "channels", "master,nixos-unstable,auto", "Comma-separated channels to check ('auto' discovers active nixos-YY.MM releases from Hydra)")
	flag.StringVar(&platformsFlag, "platforms", strings.Join(defaultPlatforms, ","), "Comma-separated platforms (x86_64-darwin is always ignored)")
	flag.StringVar(&platformsShort, "p", "", "Comma-separated platforms (shorthand)")

	flag.BoolVar(&failedOnly, "failed-only", false, "Only print failing packages")
	flag.BoolVar(&failedOnlyShort, "x", false, "Only print failing packages (shorthand)")
	flag.BoolVar(&showBroken, "show-broken", false, "Include meta.broken packages during --team evaluation")
	flag.BoolVar(&allowFailures, "allow-failures", false, "Exit 0 even if some packages failed (useful in Pages workflows)")

	flag.StringVar(&projectFlag, "project", "nixpkgs", "Hydra project when using --file directly without --channels routing")
	flag.StringVar(&jobsetFlag, "jobset", "unstable", "Hydra jobset when using --file directly")
	flag.StringVar(&jobPrefixFlag, "job-prefix", "", "Hydra job prefix when using --file directly (e.g. 'nixpkgs.')")

	flag.StringVar(&userAgentFlag, "user-agent", defaultUserAgent, "HTTP User-Agent string")
	flag.StringVar(&channelsURLFlag, "channels-url", defaultChannelsURL, "Base URL for NixOS channels store-paths.xz")
	flag.StringVar(&cacheURLFlag, "cache-url", defaultCacheURL, "Nix binary cache URL")
	flag.StringVar(&hydraURLFlag, "hydra-url", defaultHydraURL, "Hydra base URL")
	flag.BoolVar(&noCacheFlag, "no-cache", false, "Skip store-paths.xz and narinfo checks; query Hydra directly")
	flag.BoolVar(&cacheOnlyFlag, "cache-only", false, "Only check store-paths.xz and narinfo; never query Hydra")
	flag.IntVar(&workersFlag, "workers", 16, "Concurrency for narinfo HEAD checks")
	flag.IntVar(&evalWorkersFlag, "eval-workers", 3, "Concurrency for nix eval processes (across channels and test chunks)")
	flag.DurationVar(&hydraIntervalFlag, "hydra-interval", time.Second, "Minimum interval between Hydra requests")
	flag.DurationVar(&jobTimeoutFlag, "job-timeout", 30*time.Minute, "Strict overall timeout per run (0 disables)")
	flag.StringVar(&formatFlag, "format", "markdown", "Output format: markdown, json, or html")
	flag.StringVar(&htmlOutFlag, "html-out", "", "Optional path to also write rendered HTML dashboard")
	flag.StringVar(&jsonOutFlag, "json-out", "", "Optional path to also write raw JSON entries")
	flag.StringVar(&titleFlag, "title", "NGI · Nixpkgs Hydra Build Matrix", "Dashboard title for HTML output")
	flag.BoolVar(&verboseFlag, "verbose", false, "Print progress details to stderr")
	flag.BoolVar(&verboseShort, "v", false, "Print progress details to stderr (shorthand)")
	flag.Var(&sources, "source", "Override nixpkgs source for a channel or eval key, e.g. --source master=/path/to/nixpkgs")

	flag.Parse()

	filePath := fileFlag
	if filePath == "" {
		filePath = fileShort
	}
	if teamFlag == "" && filePath == "" {
		fmt.Fprintln(os.Stderr, "Error: specify either --team <name> or --file <path> (or use `report` subcommand).")
		flag.Usage()
		os.Exit(2)
	}

	platInput := platformsFlag
	if platformsShort != "" {
		platInput = platformsShort
	}

	return Config{
		Team:          teamFlag,
		File:          filePath,
		Channels:      splitCSV(channelsFlag, false),
		Platforms:     splitCSV(platInput, true),
		FailedOnly:    failedOnly || failedOnlyShort,
		ShowBroken:    showBroken,
		AllowFailures: allowFailures,
		Project:       projectFlag,
		Jobset:        jobsetFlag,
		JobPrefix:     jobPrefixFlag,
		UserAgent:     userAgentFlag,
		ChannelsURL:   strings.TrimRight(channelsURLFlag, "/"),
		CacheURL:      strings.TrimRight(cacheURLFlag, "/"),
		HydraURL:      strings.TrimRight(hydraURLFlag, "/"),
		NoCache:       noCacheFlag,
		CacheOnly:     cacheOnlyFlag,
		Workers:       workersFlag,
		EvalWorkers:   max(1, evalWorkersFlag),
		HydraInterval: hydraIntervalFlag,
		JobTimeout:    jobTimeoutFlag,
		Format:        strings.ToLower(formatFlag),
		HTMLOut:       htmlOutFlag,
		JSONOut:       jsonOutFlag,
		Title:         titleFlag,
		Verbose:       verboseFlag || verboseShort,
		SourceMap:     parseSourceOverrides(sources),
	}
}

func runDiscoverSubcommand(args []string) int {
	fs := flag.NewFlagSet("discover", flag.ExitOnError)

	var (
		channelsFlag  string
		platformsFlag string
		userAgent     string
		channelsURL   string
		hydraURL      string
		verbose       bool
	)

	fs.StringVar(&channelsFlag, "channels", "master,nixos-unstable,auto", "Comma-separated channels ('auto' discovers active nixos-YY.MM releases from Hydra)")
	fs.StringVar(&platformsFlag, "platforms", strings.Join(defaultPlatforms, ","), "Comma-separated platforms (x86_64-darwin is always ignored)")
	fs.StringVar(&userAgent, "user-agent", defaultUserAgent, "HTTP User-Agent string")
	fs.StringVar(&channelsURL, "channels-url", defaultChannelsURL, "Base URL for NixOS channels")
	fs.StringVar(&hydraURL, "hydra-url", defaultHydraURL, "Hydra base URL")
	fs.BoolVar(&verbose, "verbose", false, "Print discovery details to stderr")
	_ = fs.Parse(args)

	ctx := context.Background()
	cache := newCacheLookup(strings.TrimRight(channelsURL, "/"), defaultCacheURL, userAgent, 4)
	targets, err := resolveChannels(ctx, cache.client, strings.TrimRight(hydraURL, "/"), strings.TrimRight(channelsURL, "/"), userAgent, splitCSV(channelsFlag, false), verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 2
	}

	type matrixItem struct {
		Channel  string `json:"channel"`
		Platform string `json:"platform"`
	}
	var items []matrixItem
	for _, target := range targets {
		for _, arch := range splitCSV(platformsFlag, true) {
			route, ok := target.Routes[arch]
			if !ok {
				continue
			}
			if route.CheckEOL {
				active, reason := isJobsetActive(ctx, cache.client, strings.TrimRight(hydraURL, "/"), route.HydraProject, route.HydraJobset, userAgent)
				if !active {
					if verbose {
						fmt.Fprintf(os.Stderr, "Skipping %s (%s): %s\n", target.Name, arch, reason)
					}
					continue
				}
			}
			items = append(items, matrixItem{
				Channel:  target.Name,
				Platform: arch,
			})
		}
	}

	payload := struct {
		Include []matrixItem `json:"include"`
	}{Include: items}
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(payload); err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding matrix JSON: %v\n", err)
		return 2
	}
	return 0
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "report":
			os.Exit(runReportSubcommand(os.Args[2:]))
		case "discover":
			os.Exit(runDiscoverSubcommand(os.Args[2:]))
		}
	}

	cfg := parseFlags()
	ctx := context.Background()
	if cfg.JobTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.JobTimeout)
		defer cancel()
	}

	cache := newCacheLookup(cfg.ChannelsURL, cfg.CacheURL, cfg.UserAgent, cfg.Workers)
	hydra := newHydraClient(cfg.HydraURL, cfg.UserAgent, cfg.HydraInterval)

	var entries []CheckEntry
	var err error

	if cfg.Team != "" {
		entries, err = runTeamMultiChannel(ctx, cfg, cache, hydra)
	} else {
		entries, err = runSingleFile(ctx, cfg, cache, hydra)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(2)
	}

	if cfg.JSONOut != "" {
		if err := writeJSONFile(cfg.JSONOut, entries); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing JSON: %v\n", err)
			os.Exit(2)
		}
	}
	if cfg.HTMLOut != "" {
		if err := renderHTMLReport(cfg.HTMLOut, cfg.Title, entries); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing HTML: %v\n", err)
			os.Exit(2)
		}
	}

	switch cfg.Format {
	case "json":
		printJSON(entries, cfg.FailedOnly)
	case "html":
		outPath := cfg.HTMLOut
		if outPath == "" {
			outPath = "dist/index.html"
			if err := renderHTMLReport(outPath, cfg.Title, entries); err != nil {
				fmt.Fprintf(os.Stderr, "Error writing HTML: %v\n", err)
				os.Exit(2)
			}
		}
		fmt.Fprintf(os.Stderr, "Wrote HTML report to %s\n", outPath)
	default:
		printMarkdown(entries, cfg.FailedOnly)
	}

	if !cfg.AllowFailures {
		for _, e := range entries {
			if !e.OK {
				os.Exit(1)
			}
		}
	}
}

func runSingleFile(ctx context.Context, cfg Config, cache *CacheLookup, hydra *HydraClient) ([]CheckEntry, error) {
	allItems, err := loadPackagesFile(cfg.File)
	if err != nil {
		return nil, err
	}
	if cfg.Verbose {
		fmt.Fprintf(os.Stderr, "Loaded %d entries from %s\n", len(allItems), cfg.File)
	}

	var entries []CheckEntry
	for _, platform := range cfg.Platforms {
		items := packagesForPlatform(allItems, platform)
		route := PlatformRoute{
			HydraProject: cfg.Project,
			HydraJobset:  cfg.Jobset,
			JobPrefix:    cfg.JobPrefix,
		}
		res := checkTarget(ctx, cfg, cache, hydra, cfg.Jobset, platform, route, items)
		entries = append(entries, res...)
	}
	return entries, nil
}

func runTeamMultiChannel(ctx context.Context, cfg Config, cache *CacheLookup, hydra *HydraClient) ([]CheckEntry, error) {
	targets, err := resolveChannels(ctx, cache.client, cfg.HydraURL, cfg.ChannelsURL, cfg.UserAgent, cfg.Channels, cfg.Verbose)
	if err != nil {
		return nil, err
	}

	type plannedRoute struct {
		channel string
		arch    string
		route   PlatformRoute
		source  string
	}

	type evalKey struct {
		source string
		arch   string
	}

	var plan []plannedRoute
	evalJobs := make(map[evalKey]bool) // value: includeTests

	for _, target := range targets {
		for _, arch := range cfg.Platforms {
			route, ok := target.Routes[arch]
			if !ok {
				continue
			}

			if route.CheckEOL {
				active, reason := isJobsetActive(ctx, cache.client, cfg.HydraURL, route.HydraProject, route.HydraJobset, cfg.UserAgent)
				if !active {
					fmt.Fprintf(os.Stderr, "Skipping %s (%s): %s\n", target.Name, arch, reason)
					continue
				}
			}

			src := route.EvalURL
			if override, ok := cfg.SourceMap[target.Name+":"+arch]; ok {
				src = override
			} else if override, ok := cfg.SourceMap[route.ChannelName]; ok {
				src = override
			} else if override, ok := cfg.SourceMap[target.Name]; ok {
				src = override
			}

			plan = append(plan, plannedRoute{
				channel: target.Name,
				arch:    arch,
				route:   route,
				source:  src,
			})
			key := evalKey{source: src, arch: arch}
			if route.HydraProject == "nixos" {
				evalJobs[key] = true
			} else if _, exists := evalJobs[key]; !exists {
				evalJobs[key] = false
			}
		}
	}

	// Evaluate each distinct (nixpkgs source, system) and bound total concurrent nix eval processes via nixSem.
	evalResults := make(map[evalKey][]PackageItem)
	var evalMu sync.Mutex
	var evalErr error
	var wg sync.WaitGroup
	nixSem := make(chan struct{}, max(1, cfg.EvalWorkers))

	for jobKey, includeTests := range evalJobs {
		wg.Add(1)
		go func(k evalKey, withTests bool) {
			defer wg.Done()

			if cfg.Verbose {
				fmt.Fprintf(os.Stderr, "[eval] team=%s system=%s tests=%v source=%s\n", cfg.Team, k.arch, withTests, k.source)
			}
			items, err := evaluateTeamPackages(ctx, k.source, cfg.Team, []string{k.arch}, cfg.ShowBroken, withTests, nixSem)
			evalMu.Lock()
			if err != nil && evalErr == nil {
				evalErr = err
			} else if err == nil {
				evalResults[k] = items
			}
			evalMu.Unlock()
		}(jobKey, includeTests)
	}
	wg.Wait()
	if evalErr != nil {
		return nil, evalErr
	}

	// Run cache + Hydra verification per planned (channel, arch).
	var entries []CheckEntry
	for _, step := range plan {
		items := evalResults[evalKey{source: step.source, arch: step.arch}]
		res := checkTarget(ctx, cfg, cache, hydra, step.channel, step.arch, step.route, items)
		entries = append(entries, res...)
	}
	return entries, nil
}

// hydraJobTarget returns the Hydra job prefix and attribute name for an item on route.
// Returns ok=false when a NixOS VM test is scheduled against a non-nixos jobset.
func hydraJobTarget(route PlatformRoute, item PackageItem) (prefix, attr string, ok bool) {
	isTest := item.IsTest || strings.HasPrefix(item.Name, "nixosTests.")
	if !isTest {
		return route.JobPrefix, item.Name, true
	}
	if route.HydraProject != "nixos" {
		return "", "", false
	}
	return "nixos.tests.", strings.TrimPrefix(item.Name, "nixosTests."), true
}

func checkTarget(
	ctx context.Context,
	cfg Config,
	cache *CacheLookup,
	hydra *HydraClient,
	channel string,
	platform string,
	route PlatformRoute,
	items []PackageItem,
) []CheckEntry {
	filtered := make([]PackageItem, 0, len(items))
	for _, item := range items {
		if _, _, ok := hydraJobTarget(route, item); ok {
			filtered = append(filtered, item)
		}
	}

	var hits map[string]string
	if !cfg.NoCache {
		hits = cache.CheckPackages(ctx, route.ChannelName, filtered, cfg.Verbose)
	} else {
		hits = make(map[string]string)
	}

	results := make([]CheckEntry, 0, len(filtered))
	hydraQueries := 0
	failures := 0
	deadlineWarned := false

	for _, item := range filtered {
		jobPrefix, jobAttr, _ := hydraJobTarget(route, item)
		jobURL := fmt.Sprintf("%s/job/%s/%s/%s%s.%s/all",
			cfg.HydraURL, route.HydraProject, route.HydraJobset, jobPrefix, jobAttr, platform)
		var status, finalURL string

		if item.EvalFailed {
			status = "Eval failed"
			finalURL = jobURL
		} else if narURL, ok := hits[item.Name]; ok {
			status = "Succeeded"
			finalURL = narURL
		} else if cfg.CacheOnly {
			status = "Not cached"
			finalURL = jobURL
		} else if ctx.Err() != nil {
			if !deadlineWarned {
				fmt.Fprintf(os.Stderr, "WARNING: Run deadline reached (%v); marking remaining uncached entries as %s.\n", ctx.Err(), hydraThrottledStatus)
				deadlineWarned = true
			}
			status = hydraThrottledStatus
			finalURL = jobURL
		} else {
			hydraQueries++
			status, finalURL = hydra.QueryBuildStatus(
				ctx, route.HydraProject, route.HydraJobset, jobPrefix, jobAttr, platform,
			)
		}

		isOK := okStatuses[status]
		if !isOK {
			failures++
		}

		displayChannel := channel
		if platform == "aarch64-darwin" && route.ChannelName != "" && channel != "master" {
			displayChannel = route.ChannelName
		}

		results = append(results, CheckEntry{
			Channel:  displayChannel,
			Platform: platform,
			Package:  item.Name,
			Status:   status,
			URL:      finalURL,
			OK:       isOK,
		})
	}

	if cfg.Verbose {
		fmt.Fprintf(os.Stderr, "[%s/%s] total=%d cached=%d hydra=%d failed=%d\n",
			channel, platform, len(filtered), len(hits), hydraQueries, failures)
	}

	return results
}

func printMarkdown(entries []CheckEntry, failedOnly bool) {
	type groupKey struct {
		channel  string
		platform string
	}

	var current groupKey
	headerPrinted := false

	for _, e := range entries {
		if failedOnly && e.OK {
			continue
		}
		key := groupKey{channel: e.Channel, platform: e.Platform}
		if key != current || !headerPrinted {
			current = key
			headerPrinted = true
			fmt.Printf("\n### %s (%s)\n\n", e.Channel, e.Platform)
			fmt.Printf("| %-50s | %-20s | %-80s |\n", "PACKAGE", "STATUS", "URL")
			fmt.Printf("| %-50s | %-20s | %-80s |\n", strings.Repeat("-", 20), strings.Repeat("-", 20), strings.Repeat("-", 20))
		}
		fmt.Printf("| %-50s | %-20s | %-80s |\n", e.Package, e.Status, e.URL)
	}
}

func printJSON(entries []CheckEntry, failedOnly bool) {
	out := entries
	if failedOnly {
		out = make([]CheckEntry, 0)
		for _, e := range entries {
			if !e.OK {
				out = append(out, e)
			}
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
