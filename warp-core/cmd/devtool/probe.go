package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/route/wireguard"
)

// probeCmd runs the L0 health check for real: a handshake per endpoint.
//
// This is the only part of the tool that touches the network on purpose, and it
// is never run by CI (the runners cannot reach WARP). On a filtered connection
// it answers the question the app cannot answer without it: which endpoint
// addresses are actually alive from here.
func probeCmd(args []string) {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	dataDir := fs.String("data", "./dev-data", "data directory (identity.json + device.json)")
	configPath := fs.String("config", "", "optional configuration file")
	directory := fs.String("f", "", "optional warp_endpoints.json (otherwise the built-in seed pools)")
	country := fs.String("country", "", "only this country code (needs -f)")
	ports := fs.String("ports", "2408,500,1701,4500", "comma separated ports to try")
	limit := fs.Int("limit", 16, "maximum number of endpoints to probe")
	concurrency := fs.Int("concurrency", 8, "parallel handshakes")
	timeout := fs.Duration("timeout", 3*time.Second, "timeout per handshake")
	trace := fs.Bool("trace", false, "after the handshakes, read cdn-cgi/trace inside the tunnel (L1)")
	traceLimit := fs.Int("trace-limit", 3, "how many of the fastest endpoints get the L1 check")
	traceTimeout := fs.Duration("trace-timeout", 10*time.Second, "timeout per L1 check")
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

	timeoutMs := *timeout
	picker := &endpoints.Selector{
		Ports: parsePorts(*ports),
		Max:   *limit,
	}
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
		if *country != "" {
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
		fail("no endpoint to probe")
	}

	prober := &endpoints.Prober{
		Handshaker: &wireguard.Prober{Params: wireguard.Params{
			PrivateKey:    id.PrivateKey,
			PeerPublicKey: dev.PeerPublicKey,
			MTU:           cfg.Warp.WG.MTU,
			KeepaliveS:    cfg.Warp.WG.KeepaliveS,
		}},
		Concurrency: *concurrency,
		Timeout:     timeoutMs,
	}

	fmt.Printf("probing        : %d endpoint(s), concurrency %d, timeout %s\n", len(cands), *concurrency, timeoutMs.String())
	fmt.Printf("peer           : %s\n", dev.PeerPublicKey)

	start := time.Now()
	alive, failed := prober.ProbeAll(context.Background(), cands)
	elapsed := time.Since(start)

	sort.SliceStable(alive, func(i, j int) bool { return alive[i].RTT < alive[j].RTT })
	for _, c := range alive {
		fmt.Printf("  ok    %-34s rtt=%-8s claim=%-2s\n", c.Key(), c.RTT.String(), orDash(c.ClaimedCountry()))
	}
	for i, f := range failed {
		if i >= 10 {
			fmt.Printf("  … %d more failed\n", len(failed)-i)
			break
		}
		fmt.Printf("  fail  %-34s %v\n", f.Candidate.Key(), shortErr(f.Err))
	}

	fmt.Printf("\n%d/%d alive in %s\n", len(alive), len(cands), elapsed.Round(time.Millisecond))
	if len(alive) == 0 {
		os.Exit(1)
	}

	if !*trace {
		return
	}

	// L1: the handshake only says the edge is alive. The trace request is what
	// says the traffic really left through WARP and which country sites will
	// see — the only measurement allowed to put a country in the UI.
	limitTrace := *traceLimit
	if limitTrace <= 0 || limitTrace > len(alive) {
		limitTrace = len(alive)
	}
	verifyURL := cfg.Endpoints.VerifyURL
	if verifyURL == "" {
		verifyURL = wireguard.DefaultVerifyURL
	}

	tracer := &wireguard.Tracer{
		Params: wireguard.Params{
			PrivateKey:    id.PrivateKey,
			PeerPublicKey: dev.PeerPublicKey,
			MTU:           cfg.Warp.WG.MTU,
			KeepaliveS:    cfg.Warp.WG.KeepaliveS,
		},
		VerifyURL: verifyURL,
		Timeout:   *traceTimeout,
	}

	want := *country
	if want == "" {
		want = endpoints.CountryAuto
	}

	fmt.Printf("trace (L1)     : %d endpoint(s), url %s, wanted %s\n", limitTrace, verifyURL, want)

	verified := 0
	for i := 0; i < limitTrace; i++ {
		tctx, cancel := context.WithTimeout(context.Background(), *traceTimeout)
		cand, verdict, err := endpoints.Verify(tctx, tracer, alive[i], want, time.Now())
		cancel()

		if err != nil {
			fmt.Printf("  fail   %-34s %v\n", alive[i].Key(), shortErr(err))
			continue
		}
		if verdict.OK() {
			verified++
		}
		fmt.Printf("  %-6s %-34s loc=%-2s colo=%-3s warp=%-3s %s\n",
			strings.ToUpper(string(verdict.Verdict)),
			cand.Key(),
			orDash(cand.Loc),
			orDash(cand.Colo),
			orDash(verdict.Warp),
			verdict.Reason,
		)
	}

	fmt.Printf("\n%d/%d verified through the tunnel\n", verified, limitTrace)
	if verified == 0 {
		os.Exit(1)
	}
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "no handshake response (timeout)"
	}
	return err.Error()
}

// fail prints and exits; devtool is allowed to be blunt.
func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "devtool: "+format+"\n", args...)
	os.Exit(1)
}
