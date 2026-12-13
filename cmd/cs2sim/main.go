// Command cs2sim simulates CS2 servers sending HTTP logs and verifies the
// proxy stored and forwarded them byte for byte.
//
//	cs2sim run    -target http://localhost:8080/ingest -servers 20
//	cs2sim verify -manifest sim-out/manifest.json -proxy http://localhost:8080 -receiver http://localhost:9090
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cs2-log-proxy/internal/sim"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	switch os.Args[1] {
	case "run":
		run(ctx, os.Args[2:])
	case "verify":
		verify(ctx, os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: cs2sim run|verify [flags]  (-h for flags)")
	os.Exit(2)
}

func run(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var c sim.Config
	fs.StringVar(&c.Target, "target", "http://localhost:8080/ingest", "proxy ingest URL")
	fs.IntVar(&c.Servers, "servers", 10, "number of simulated CS2 servers")
	fs.IntVar(&c.Matches, "matches", 2, "matches per server")
	fs.DurationVar(&c.MatchDuration, "duration", 30*time.Second, "wall-clock length of each match")
	fs.Float64Var(&c.LinesPerSec, "lines", 20, "log lines per server per second")
	fs.DurationVar(&c.Flush, "flush", time.Second, "send interval per server")
	fs.IntVar(&c.MaxChunk, "max-chunk", 16<<10, "max bytes per request")
	fs.DurationVar(&c.Timeout, "timeout", 5*time.Second, "request timeout")
	fs.Float64Var(&c.LostAck, "lost-ack", 0.02, "probability of treating a success as a failure")
	fs.DurationVar(&c.DrainTimeout, "drain-timeout", 3*time.Minute, "how long to keep retrying a match's tail")
	fs.StringVar(&c.UniqueToken, "unique-token", "sim", "X-Server-Unique-Token prefix (server i sends <prefix>-<i>)")
	fs.StringVar(&c.OutDir, "out", "sim-out", "output directory for sources and manifest")
	fs.Uint64Var(&c.Seed, "seed", uint64(time.Now().UnixNano()), "random seed")
	fs.Parse(args)

	slog.Info("starting simulation", "servers", c.Servers, "matches", c.Matches, "duration", c.MatchDuration, "target", c.Target)
	man, err := sim.Run(ctx, c)
	if err != nil {
		slog.Error("simulation failed", "err", err)
		os.Exit(1)
	}
	slog.Info("simulation done", "requests", man.Stats.Requests, "failures", man.Stats.Failures,
		"lost_acks", man.Stats.LostAcks, "bytes", man.Stats.Bytes, "undelivered_matches", man.Stats.Undeliver)
}

func verify(ctx context.Context, args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	var c sim.VerifyConfig
	fs.StringVar(&c.Manifest, "manifest", "sim-out/manifest.json", "manifest written by run")
	fs.StringVar(&c.Proxy, "proxy", "http://localhost:8080", "proxy base URL")
	fs.StringVar(&c.Receiver, "receiver", "", "mock receiver base URL (empty skips forwarding check)")
	fs.DurationVar(&c.Wait, "wait", 60*time.Second, "keep retrying until forwarding catches up")
	fs.Parse(args)

	rep, err := sim.Verify(ctx, c)
	if err != nil {
		slog.Error("verify failed", "err", err)
		os.Exit(1)
	}
	for _, p := range rep.Problems {
		fmt.Println("FAIL", p)
	}
	fmt.Printf("matches=%d undelivered=%d stored_ok=%d", rep.Matches, rep.Undelivered, rep.StoredOK)
	if rep.CheckForwarded {
		fmt.Printf(" forwarded_ok=%d", rep.ForwardedOK)
	}
	fmt.Println()
	if !rep.OK() {
		fmt.Println("RESULT: FAIL")
		os.Exit(1)
	}
	fmt.Println("RESULT: PASS (every delivered match is byte-identical)")
}
