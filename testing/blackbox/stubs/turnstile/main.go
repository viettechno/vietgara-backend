// Command turnstile is the stubbed Cloudflare Turnstile of the blackbox
// suite's stubbed target: the verification endpoint the backend calls
// (TURNSTILE_VERIFY_URL) answers success for the token "pass" and failure for
// any other. `turnstile healthcheck` probes a running instance, for the image's
// HEALTHCHECK.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"time"
)

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(addr))
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /siteverify", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": r.PostForm.Get("response") == "pass"})
	})

	slog.Info("turnstile stub listening", "addr", addr)

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("turnstile stub", "err", err)
		os.Exit(1)
	}
}

func healthcheck(addr string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// The stub probes its own listener on loopback; addr is its own ADDR.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+addr+"/healthz", http.NoBody) //nolint:gosec // G704: fixed loopback host
	if err != nil {
		return 1
	}

	resp, err := http.DefaultClient.Do(req) //nolint:gosec // G704: fixed loopback host
	if err != nil {
		return 1
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 1
	}

	return 0
}
