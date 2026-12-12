// Package ui serves alert-tuner's local web UI: one embedded page plus the
// JSON API from package api. Nothing is fetched from the internet, so it works
// the same in air-gapped environments.
package ui

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/api"
)

// Page is the UI. The public demo build injects a WebAssembly loader into it.
//
//go:embed index.html
var Page []byte

// Data is the finished backtest the UI shows.
type Data = api.Data

// Handler serves the page and the API.
func Handler(d *Data) http.Handler {
	a := api.New(d)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		// Self-contained by policy: the page may not load anything from the network.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(Page)
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.Answer(r.URL.Path, r.URL.Query())
		var apiErr *api.Error
		if errors.As(err, &apiErr) {
			http.Error(w, apiErr.Msg, apiErr.Status)
			return
		}
		writeJSON(w, v)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// Serve listens on addr (falling back to a free port if it is taken), prints
// the URL, optionally opens the browser, and serves until ctx is cancelled.
func Serve(ctx context.Context, d *Data, addr string, openBrowser bool, log io.Writer) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			return err
		}
		if ln, err = net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
			return err
		}
	}
	url := "http://" + ln.Addr().String()
	fmt.Fprintf(log, "alert-tuner UI: %s  (Ctrl+C to stop)\n", url)
	if openBrowser {
		go open(url)
	}
	srv := &http.Server{Handler: Handler(d), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func open(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
