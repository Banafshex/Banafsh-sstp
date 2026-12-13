package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/endpoints"
)

// endpointsCmd inspects a directory file offline: no socket, no probe. It is how
// a newly generated warp_endpoints.json is sanity-checked before it is
// published, and it is the CI smoke test for the parser.
func endpointsCmd(args []string) {
	fs := flag.NewFlagSet("endpoints", flag.ExitOnError)
	path := fs.String("f", "", "directory file to parse (warp_endpoints.json)")
	country := fs.String("country", "", "show only this country (DE, NL, ...)")
	ports := fs.String("ports", "", "comma separated fallback ports, e.g. 2408,500")
	_ = fs.Parse(args)

	if *path == "" {
		fmt.Fprintln(os.Stderr, "devtool endpoints: -f is required")
		os.Exit(2)
	}
	data, err := os.ReadFile(*path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	dir, err := endpoints.ParseDirectory(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	sel := &endpoints.Selector{Directory: dir, Ports: parsePorts(*ports)}
	list, err := sel.Candidates(*country)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("directory      : %s\n", *path)
	fmt.Printf("version        : %d\n", dir.Version)
	if !dir.GeneratedAt.IsZero() {
		fmt.Printf("generated at   : %s\n", dir.GeneratedAt.Format("2006-01-02T15:04:05Z"))
	}
	if dir.Sample {
		fmt.Println("notice         : SAMPLE FILE — the countries in it are made up")
	}
	fmt.Printf("endpoints      : %d\n", len(dir.Candidates()))
	if rejected := dir.Rejected(); len(rejected) > 0 {
		fmt.Printf("rejected       : %d\n", len(rejected))
		for i, reason := range rejected {
			if i >= 5 {
				fmt.Println("                 …")
				break
			}
			fmt.Printf("                 %s\n", reason)
		}
	}
	if blocked := dir.BlockedSet(); len(blocked) > 0 {
		fmt.Printf("blocked colos  : %s\n", strings.Join(sortedKeys(blocked), " "))
	}

	fmt.Printf("\ncountries (claim only, until trace confirms):\n")
	for _, stat := range dir.Countries() {
		fmt.Printf("  %-2s  endpoints=%-3d masque=%-2d measured=%-3d verified=%-2d best=%-6s colo=%-3s  %s\n",
			stat.Code, stat.Endpoints, stat.Masque, stat.Measured, stat.Verified,
			rttText(stat.BestRTT), orDash(stat.Colo), stat.State())
	}

	fmt.Printf("\ncandidates (%d):\n", len(list))
	for i, c := range list {
		if i >= 40 {
			fmt.Printf("  … %d more\n", len(list)-i)
			break
		}
		fmt.Printf("  %-32s score=%.4f rtt=%-6s claim=%-2s loc=%-2s colo=%-3s src=%s\n",
			c.Key(), c.Score, rttText(c.RTT), orDash(c.ClaimedCountry()), orDash(c.Loc), orDash(c.Colo), c.Source)
	}
}

// traceCmd runs the trace parser and the country judge on a saved response, so
// the verdict logic can be checked without bringing a tunnel up.
func traceCmd(args []string) {
	fs := flag.NewFlagSet("trace", flag.ExitOnError)
	path := fs.String("f", "", "saved cdn-cgi/trace response")
	country := fs.String("country", endpoints.CountryAuto, "country the user asked for (auto allowed)")
	_ = fs.Parse(args)

	if *path == "" {
		fmt.Fprintln(os.Stderr, "devtool trace: -f is required")
		os.Exit(2)
	}
	data, err := os.ReadFile(*path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	trace, err := endpoints.ParseTrace(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	verdict := endpoints.Judge(*country, trace)
	fmt.Printf("ip             : %s\n", orDash(trace.IP))
	fmt.Printf("loc            : %s\n", orDash(trace.Loc))
	fmt.Printf("colo           : %s\n", orDash(trace.Colo))
	fmt.Printf("warp           : %s\n", orDash(trace.Warp))
	fmt.Printf("want           : %s\n", *country)
	fmt.Printf("verdict        : %s\n", verdict.Verdict)
	fmt.Printf("reason         : %s\n", verdict.Reason)
	if !verdict.OK() {
		os.Exit(1)
	}
}

func parsePorts(raw string) []int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := make([]int, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil || v < 1 || v > 65535 {
			fmt.Fprintf(os.Stderr, "devtool: %q is not a port\n", part)
			os.Exit(2)
		}
		out = append(out, v)
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func rttText(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	return d.String()
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
