package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/config"
)

func TestBuildChainDropsUnusableWorker(t *testing.T) {
	cfg := config.Default()
	// No worker instance is configured, so the stage cannot be attempted.
	chain, err := BuildChain(cfg)
	if err != nil {
		t.Fatalf("BuildChain: %v", err)
	}
	if len(chain) != 4 {
		t.Fatalf("chain = %v, want the four WARP stages", chain)
	}
	for _, stage := range chain {
		if stage == config.StageWorker {
			t.Fatal("worker must be dropped when nothing is configured")
		}
	}
}

// U12: asking for the Worker in mode "worker" without an instance is a
// configuration error, not a panic and not a silent empty chain.
func TestBuildChainWorkerModeWithoutInstance(t *testing.T) {
	cfg := config.Default()
	cfg.Mode = config.StageWorker
	cfg.FallbackChain = []string{config.StageWorker}

	if _, err := BuildChain(cfg); err == nil {
		t.Fatal("mode=worker without an instance must fail")
	} else if !strings.Contains(err.Error(), "worker") {
		t.Fatalf("error should name the worker: %v", err)
	}

	// With an instance it becomes a usable stage.
	cfg.Worker.Enabled = true
	cfg.Worker.Instances = []config.WorkerInstance{{URL: "https://worker.example.workers.dev"}}
	chain, err := BuildChain(cfg)
	if err != nil {
		t.Fatalf("BuildChain: %v", err)
	}
	if len(chain) != 1 || chain[0] != config.StageWorker {
		t.Fatalf("chain = %v, want just the worker", chain)
	}
}

func TestBuildChainValidatesStages(t *testing.T) {
	cfg := config.Default()

	cfg.FallbackChain = []string{config.StageWireGuard, "carrier-pigeon"}
	if _, err := BuildChain(cfg); err == nil {
		t.Fatal("an unknown stage must be rejected")
	}

	cfg.FallbackChain = []string{config.StageWireGuard, config.StageWireGuard}
	chain, err := BuildChain(cfg)
	if err != nil {
		t.Fatalf("BuildChain: %v", err)
	}
	if len(chain) != 1 {
		t.Fatalf("duplicates must collapse: %v", chain)
	}

	cfg.FallbackChain = nil
	if _, err := BuildChain(cfg); err == nil {
		t.Fatal("an empty chain must be rejected")
	}

	if _, err := BuildChain(nil); err == nil {
		t.Fatal("a nil config must be rejected")
	}
}

func TestNewFromConfigUsesStageTimeouts(t *testing.T) {
	cfg := config.Default()
	e, err := NewFromConfig(cfg, &fakeRunner{})
	if err != nil {
		t.Fatalf("NewFromConfig: %v", err)
	}
	if got := e.Chain(); len(got) != 4 {
		t.Fatalf("chain = %v", got)
	}
	if e.opts.Timeouts[config.StageWireGuard] != 5*time.Second {
		t.Fatalf("wireguard timeout = %v, want 5s", e.opts.Timeouts[config.StageWireGuard])
	}
	if e.attemptsFor(config.StageWireGuard) != 2 {
		t.Fatalf("wireguard attempts = %d, want 2", e.attemptsFor(config.StageWireGuard))
	}
}
