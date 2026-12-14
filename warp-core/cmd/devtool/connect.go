package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/engine"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/route/wireguard"
)

// connectCmd is the whole chain in one process: rank the endpoints with real
// handshakes, let the engine walk the WireGuard stage, bring the data path up,
// and prove with cdn-cgi/trace that traffic really leaves through WARP.
//
// It is the closest thing to "the app, without the app" and the only command
// that answers "does my registered device actually connect from this network?".
// Not shipped, and never run by CI: the runners cannot reach WARP.
func connectCmd(args []string) {
	fs := flag.NewFlagSet("connect", flag.ExitOnError)
	dataDir := fs.String("data", "./dev-data", "data directory (identity.json + device.json)")
	configPath := fs.String("config", "", "optional configuration file")
	directory := fs.String("f", "", "optional warp_endpoints.json (otherwise the seed pools)")
	country := fs.String("country", "auto", "wanted exit country (auto accepts any)")
	ports := fs.String("ports", "2408,500,1701,4500", "comma separated ports to try")
	limit := fs.Int("limit", 8, "how many endpoints to rank by handshake")
	concurrency := fs.Int("concurrency", 8, "parallel handshakes while ranking")
	probeTimeout := fs.Duration("probe-timeout", 3*time.Second, "timeout per ranking handshake")
	timeout := fs.Duration("timeout", 25*time.Second, "deadline for one connection attempt")
	attempts := fs.Int("attempts", 3, "how many endpoints the engine may try")
	hold := fs.Duration("hold", 0, "keep the tunnel open this long after it verified")
	noVerify := fs.Bool("no-verify", false, "connect without reading cdn-cgi/trace")
	fs.Parse(args)

	cfg := config.Default()
	if *configPath != "" {
		loaded, err := config.LoadFile(*configPath)
		if err != nil {
			fail("invalid config: %v", err)
		}
		cfg = loaded
	}

	id, err := identity.Load(*dataDir)
	if err != nil {
		fail("no identity in %s (run register first): %v", *dataDir, err)
	}
	dev, err := register.LoadDevice(*dataDir)
	if err != nil {
		fail("no device in %s (run register first): %v", *dataDir, err)
	}

	params := wireguard.Params{
		PrivateKey:    id.PrivateKey,
		PeerPublicKey: dev.PeerPublicKey,
		MTU:           cfg.Warp.WG.MTU,
		KeepaliveS:    cfg.Warp.WG.KeepaliveS,
	}
	if err := params.Validate(); err != nil {
		fail("the stored keys are unusable: %v", err)
	}

	picker := &endpoints.Selector{Ports: parsePorts(*ports), Max: *limit}
	if *directory != "" {
		data, err := os.ReadFile(*directory)
		if err != nil {
			fail("%v", err)
		}
		dir, err := endpoints.ParseDirectory(data)
		if err != nil {
			fail("%v", err)
		}
		picker.Directory = dir
	} else {
		if *country != "" && *country != endpoints.CountryAuto {
			fail("-country needs a directory (-f); the seed pools carry no country claims")
		}
		seed, err := endpoints.SeedCandidates(endpoints.DefaultSeedPools(), parsePorts(*ports), 8, *limit)
		if err != nil {
			fail("%v", err)
		}
		picker.Cached = seed
	}
	if len(cfg.Endpoints.Manual) > 0 {
		picker.Manual = cfg.Endpoints.Manual
	}

	cands, err := picker.Candidates(*country)
	if err != nil {
		fail("%v", err)
	}
	if len(cands) == 0 {
		fail("no endpoint to connect to")
	}

	// Rank with real handshakes first: the engine's attempts are precious, and
	// a silent endpoint must not be one of them.
	fmt.Printf("ranking        : %d endpoint(s), %d at a time\n", len(cands), *concurrency)
	prober := &endpoints.Prober{
		Handshaker:  &wireguard.Prober{Params: params},
		Concurrency: *concurrency,
		Timeout:     *probeTimeout,
	}
	alive, failed := prober.ProbeAll(context.Background(), cands)
	sort.SliceStable(alive, func(i, j int) bool { return alive[i].RTT < alive[j].RTT })
	fmt.Printf("reachable      : %d/%d handshakes answered\n", len(alive), len(cands))
	if len(alive) == 0 {
		for i, f := range failed {
			if i >= 5 {
				fmt.Printf("                 … %d more\n", len(failed)-i)
				break
			}
			fmt.Printf("  fail  %-34s %v\n", f.Candidate.Key(), shortErr(f.Err))
		}
		fail("no endpoint answered a handshake; WARP looks blocked from this network")
	}
	for i, c := range alive {
		if i >= *limit {
			break
		}
		fmt.Printf("  ok    %-34s rtt=%-8s claim=%s\n", c.Key(), c.RTT.Round(time.Millisecond), orDash(c.ClaimedCountry()))
	}

	// One attempt per endpoint, in the order the handshakes ranked them.
	var mu sync.Mutex
	next := 0
	pickNext := func(context.Context) (endpoints.Candidate, error) {
		mu.Lock()
		defer mu.Unlock()
		if next >= len(alive) {
			return endpoints.Candidate{}, fmt.Errorf("no endpoint left after %d attempt(s)", next)
		}
		cand := alive[next]
		next++
		return cand, nil
	}

	verifyURL := cfg.Endpoints.VerifyURL
	if *noVerify {
		verifyURL = ""
	} else if verifyURL == "" {
		verifyURL = wireguard.DefaultVerifyURL
	}

	var opened *wireguard.Route
	runner := &wireguard.Runner{
		Params:    params,
		Pick:      pickNext,
		VerifyURL: verifyURL,
		Country:   *country,
		OnRoute:   func(route wireguard.Route) { opened = &route },
	}

	eng, err := engine.New(engine.Options{
		Chain:     []string{config.StageWireGuard},
		Attempts:  map[string]int{config.StageWireGuard: maxInt(1, *attempts)},
		Timeouts:  map[string]time.Duration{config.StageWireGuard: *timeout},
		MaxRounds: 1,
		Runner:    runner,
	})
	if err != nil {
		fail("%v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*time.Duration(maxInt(1, *attempts))+5*time.Second)
	defer cancel()

	fmt.Printf("connecting     : verify=%s wanted=%s\n", orDash(verifyURL), *country)
	res, err := eng.Connect(ctx)
	if err != nil || opened == nil {
		for _, f := range res.Failures {
			fmt.Printf("  fail  %-10s #%d %v\n", f.Stage, f.Attempt, f.Err)
		}
		fail("not connected: %v", err)
	}

	route := *opened
	fmt.Printf("connected      : %s in %s (%d attempt(s))\n", route.Cand.Key(), res.Elapsed.Round(time.Millisecond), res.Attempts)
	if verifyURL != "" {
		fmt.Printf("trace          : loc=%s colo=%s warp=%s\n", orDash(route.Trace.Loc), orDash(route.Trace.Colo), orDash(route.Trace.Warp))
		fmt.Printf("verdict        : %s — %s\n", route.Verdict.Verdict, route.Verdict.Reason)
	} else {
		fmt.Println("trace          : skipped (-no-verify)")
	}

	if *hold > 0 {
		fmt.Printf("holding        : %s\n", hold.String())
		time.Sleep(*hold)

		// Still alive after the wait? A second request through the same tunnel
		// is the cheapest proof that the session, not just the handshake, lasts.
		if verifyURL != "" {
			hctx, hcancel := context.WithTimeout(context.Background(), 10*time.Second)
			trace, ferr := route.Tunnel.Fetch(hctx, verifyURL)
			hcancel()
			if ferr != nil {
				fmt.Printf("still alive    : no (%v)\n", ferr)
			} else {
				fmt.Printf("still alive    : yes (loc=%s colo=%s)\n", orDash(trace.Loc), orDash(trace.Colo))
			}
		}
	}

	if err := route.Session.Close(); err != nil {
		fmt.Printf("close          : %v\n", err)
	}
	fmt.Println("closed")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
