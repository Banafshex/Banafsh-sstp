// Command devtool is a development helper: it registers a real WARP device and
// inspects the stored records without an Android device or a TUN.
//
// It is not shipped. The app reaches the same packages through gomobile
// (see docs/warp/06-roadmap.md); this binary exists so that the registration and
// configuration code can be exercised in CI and on a laptop.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
)

const usage = `devtool — development helper for warp-core (not shipped)

  devtool config check -f warp.json          validate a configuration
  devtool config init  -o warp.json          write the default configuration
  devtool register     [-data DIR] [-config FILE] [-country DE] [-force]
  devtool status       [-data DIR]
  devtool endpoints    -f warp_endpoints.json [-country DE] [-ports 2408,500]
  devtool trace        -f trace.txt [-country DE|auto]
  devtool probe        [-data DIR] [-f warp_endpoints.json] [-country DE] [-limit 16] [-trace]
                         (-trace adds the L1 check: cdn-cgi/trace inside the tunnel)
  devtool connect      [-data DIR] [-country DE|auto] [-f warp_endpoints.json] [-hold 20s]
                         (rank, connect, verify through the tunnel; -no-verify skips trace)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	switch os.Args[1] {
	case "config":
		configCmd(os.Args[2:])
	case "register":
		registerCmd(os.Args[2:])
	case "status":
		statusCmd(os.Args[2:])
	case "endpoints":
		endpointsCmd(os.Args[2:])
	case "trace":
		traceCmd(os.Args[2:])
	case "probe":
		probeCmd(os.Args[2:])
	case "connect":
		connectCmd(os.Args[2:])
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "devtool: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

func configCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "devtool config: expected check or init")
		os.Exit(2)
	}

	switch args[0] {
	case "check":
		fs := flag.NewFlagSet("config check", flag.ExitOnError)
		file := fs.String("f", "", "configuration file (JSON)")
		_ = fs.Parse(args[1:])
		if *file == "" {
			fmt.Fprintln(os.Stderr, "devtool config check: -f is required")
			os.Exit(2)
		}

		cfg, err := config.LoadFile(*file)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid: %v\n", err)
			os.Exit(1)
		}
		for _, warning := range cfg.Warnings {
			fmt.Printf("warning: %s\n", warning)
		}
		fmt.Printf("ok: version=%d country=%s mode=%s chain=%s\n",
			cfg.Version, cfg.Country, cfg.Mode, strings.Join(cfg.FallbackChain, " > "))

	case "init":
		fs := flag.NewFlagSet("config init", flag.ExitOnError)
		out := fs.String("o", "warp.json", "output file")
		country := fs.String("country", "auto", "desired country or auto")
		_ = fs.Parse(args[1:])

		cfg := config.Default()
		cfg.Country = strings.ToUpper(*country)
		if *country == "auto" {
			cfg.Country = config.CountryAuto
		}
		if err := cfg.Finish(); err != nil {
			fmt.Fprintf(os.Stderr, "invalid: %v\n", err)
			os.Exit(1)
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*out, append(data, '\n'), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("wrote %s\n", *out)

	default:
		fmt.Fprintf(os.Stderr, "devtool config: unknown subcommand %q\n", args[0])
		os.Exit(2)
	}
}

func registerCmd(args []string) {
	fs := flag.NewFlagSet("register", flag.ExitOnError)
	dataDir := fs.String("data", "./dev-data", "data directory")
	configPath := fs.String("config", "", "optional configuration file for the API settings")
	country := fs.String("country", "", "desired egress country (DE, NL, ...)")
	force := fs.Bool("force", false, "replace the stored device with a new registration")
	timeout := fs.Duration("timeout", 30*time.Second, "overall timeout")
	_ = fs.Parse(args)

	cfg := config.Default()
	if *configPath != "" {
		loaded, err := config.LoadFile(*configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid config: %v\n", err)
			os.Exit(1)
		}
		cfg = loaded
	}
	if *country != "" {
		cfg.Country = strings.ToUpper(*country)
	}
	if err := cfg.Finish(); err != nil {
		fmt.Fprintf(os.Stderr, "invalid config: %v\n", err)
		os.Exit(1)
	}

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	if *force {
		_ = register.RemoveDevice(*dataDir)
		_ = identity.Remove(*dataDir)
	} else if register.DeviceExists(*dataDir) && identity.Exists(*dataDir) {
		fmt.Println("a device is already stored; pass -force to replace it")
		statusCmd([]string{"-data", *dataDir})
		return
	}

	var id *identity.Identity
	if identity.Exists(*dataDir) {
		loaded, err := identity.Load(*dataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
			os.Exit(1)
		}
		id = loaded
		fmt.Println("reusing the stored key pair (no new device for this key)")
	} else {
		fresh, err := identity.New()
		if err != nil {
			fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
			os.Exit(1)
		}
		id = fresh
	}

	client := register.New(register.Options{
		BaseURL:       cfg.Warp.Registration.APIBase,
		Versions:      cfg.Warp.Registration.APIVersions,
		UserAgent:     cfg.Warp.Registration.UserAgent,
		ClientVersion: cfg.Warp.Registration.ClientVersion,
		DeviceModel:   cfg.Warp.Registration.DeviceModel,
		Locale:        cfg.Warp.Registration.Locale,
		Timeout:       time.Duration(cfg.Warp.Registration.TimeoutMs) * time.Millisecond,
	})

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	device, err := client.Register(ctx, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "register failed: %v\n", err)
		var apiErr *register.Error
		if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
			fmt.Fprintf(os.Stderr, "rate limited: retry after %s\n", apiErr.RetryAfter)
		}
		os.Exit(1)
	}

	if err := identity.Save(*dataDir, id); err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}
	if err := register.SaveDevice(*dataDir, device); err != nil {
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	printDevice(*dataDir, device)
}

func statusCmd(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dataDir := fs.String("data", "./dev-data", "data directory")
	_ = fs.Parse(args)

	id, err := identity.Load(*dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "no identity in %s; run register first\n", *dataDir)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	device, err := register.LoadDevice(*dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "no device in %s; run register first\n", *dataDir)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "devtool: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("public key     : %s\n", id.PublicKey)
	printDevice(*dataDir, device)

	if age := time.Since(device.CreatedAt); age > 80*24*time.Hour {
		fmt.Printf("warning        : this device is %d days old; registrations are observed to expire after ~90 days\n", int(age.Hours()/24))
	}
}

func printDevice(dataDir string, device *register.Device) {
	fmt.Printf("device id      : %s\n", device.ID)
	fmt.Printf("api version    : %s\n", device.APIVersion)
	fmt.Printf("warp enabled   : %t\n", device.WarpEnabled)
	fmt.Printf("endpoint       : %s\n", device.Endpoint)
	if device.EndpointV6 != "" {
		fmt.Printf("endpoint v6    : %s\n", device.EndpointV6)
	}
	if len(device.Ports) > 0 {
		fmt.Printf("api ports      : %v\n", device.Ports)
	}
	fmt.Printf("addresses      : %s %s\n", device.IPv4, device.IPv6)
	fmt.Printf("peer public key: %s\n", device.PeerPublicKey)
	fmt.Printf("reserved       : % x\n", device.Reserved)
	fmt.Printf("token          : %s\n", mask(device.Token))
	fmt.Printf("data directory : %s\n", dataDir)
}

// mask keeps a token recognisable without printing it.
func mask(value string) string {
	if len(value) <= 12 {
		return "***"
	}
	return value[:6] + "…" + value[len(value)-4:]
}
