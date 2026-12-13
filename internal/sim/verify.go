package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// VerifyConfig controls verification.
type VerifyConfig struct {
	Manifest string        // path to manifest.json
	Proxy    string        // proxy base URL, e.g. http://localhost:8080
	Receiver string        // mock receiver base URL; empty skips forwarding checks
	Wait     time.Duration // keep retrying mismatches until this long has passed
}

// Report summarises a verification.
type Report struct {
	Matches        int      `json:"matches"`
	Undelivered    int      `json:"undelivered"`
	StoredOK       int      `json:"stored_ok"`
	ForwardedOK    int      `json:"forwarded_ok"`
	Problems       []string `json:"problems"`
	CheckForwarded bool     `json:"-"`
}

// OK reports whether every delivered match was stored (and forwarded) exactly.
func (r Report) OK() bool { return len(r.Problems) == 0 }

// Verify compares every match the simulator sent with what the proxy stored
// and what the mock receiver got, byte for byte.
func Verify(ctx context.Context, cfg VerifyConfig) (Report, error) {
	raw, err := os.ReadFile(cfg.Manifest)
	if err != nil {
		return Report{}, err
	}
	var man Manifest
	if err := json.Unmarshal(raw, &man); err != nil {
		return Report{}, err
	}
	dir := filepath.Dir(cfg.Manifest)
	deadline := time.Now().Add(cfg.Wait)
	for {
		rep := verifyOnce(ctx, cfg, dir, man)
		if rep.OK() || time.Now().After(deadline) || ctx.Err() != nil {
			return rep, nil
		}
		time.Sleep(2 * time.Second)
	}
}

func verifyOnce(ctx context.Context, cfg VerifyConfig, dir string, man Manifest) Report {
	rep := Report{CheckForwarded: cfg.Receiver != ""}
	client := &http.Client{Timeout: 30 * time.Second}
	for _, srv := range man.Servers {
		var stored []struct {
			ID int64 `json:"id"`
		}
		if err := getJSON(ctx, client, cfg.Proxy+"/api/v1/instances/"+srv.Token+"/logs", &stored); err != nil {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: list logs: %v", srv.Token, err))
			continue
		}
		var forwarded struct {
			Logs      []string `json:"logs"`
			Anomalies []string `json:"anomalies"`
		}
		if rep.CheckForwarded {
			if err := getJSON(ctx, client, cfg.Receiver+"/logs/"+srv.Token, &forwarded); err != nil {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%s: receiver: %v", srv.Token, err))
			}
			for _, a := range forwarded.Anomalies {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%s: receiver anomaly: %s", srv.Token, a))
			}
		}
		delivered := 0
		for _, m := range srv.Matches {
			rep.Matches++
			if !m.Delivered {
				rep.Undelivered++
			}
		}
		if len(stored) != len(srv.Matches) {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: proxy has %d logs, sent %d matches", srv.Token, len(stored), len(srv.Matches)))
		}
		for i, m := range srv.Matches {
			if !m.Delivered {
				continue // sender gave up; contents are only partly sent
			}
			delivered++
			source, err := os.ReadFile(filepath.Join(dir, m.File))
			if err != nil {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %v", m.File, err))
				continue
			}
			if i < len(stored) {
				got, err := getBytes(ctx, client, cfg.Proxy+"/api/v1/logs/"+strconv.FormatInt(stored[i].ID, 10)+"/raw")
				if err != nil {
					rep.Problems = append(rep.Problems, fmt.Sprintf("%s: read stored: %v", m.File, err))
				} else if p := diff("stored", source, got); p != "" {
					rep.Problems = append(rep.Problems, m.File+": "+p)
				} else {
					rep.StoredOK++
				}
			}
			if rep.CheckForwarded {
				if i >= len(forwarded.Logs) {
					rep.Problems = append(rep.Problems, fmt.Sprintf("%s: not forwarded (receiver has %d logs)", m.File, len(forwarded.Logs)))
				} else if p := diff("forwarded", source, []byte(forwarded.Logs[i])); p != "" {
					rep.Problems = append(rep.Problems, m.File+": "+p)
				} else {
					rep.ForwardedOK++
				}
			}
		}
	}
	return rep
}

func diff(what string, want, got []byte) string {
	if bytes.Equal(want, got) {
		return ""
	}
	n := min(len(want), len(got))
	at := n
	for i := range n {
		if want[i] != got[i] {
			at = i
			break
		}
	}
	return fmt.Sprintf("%s differs: sent %d bytes, got %d, first difference at byte %d", what, len(want), len(got), at)
}

func getJSON(ctx context.Context, c *http.Client, url string, v any) error {
	b, err := getBytes(ctx, c, url)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func getBytes(ctx context.Context, c *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}
