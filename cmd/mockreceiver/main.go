// Command mockreceiver is a test receiver that rebuilds forwarded CS2 logs in
// memory so the verifier can compare them with what the simulator sent.
package main

import (
	"flag"
	"log/slog"
	"net/http"
	"os"

	"cs2-log-proxy/internal/mockrecv"
)

func main() {
	addr := flag.String("addr", ":9090", "listen address")
	failRate := flag.Float64("fail-rate", 0, "fraction of requests to fail with 500")
	latency := flag.Duration("latency", 0, "delay added to each request")
	flag.Parse()

	rc := mockrecv.New()
	rc.FailRate, rc.Latency = *failRate, *latency
	slog.Info("mock receiver listening", "addr", *addr, "fail_rate", *failRate, "latency", *latency)
	if err := http.ListenAndServe(*addr, rc.Handler()); err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}
}
