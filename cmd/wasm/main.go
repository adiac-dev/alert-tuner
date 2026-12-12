//go:build js && wasm

// Command wasm runs alert-tuner's demo backtests inside the browser for the
// public live demo. It exposes one JS function:
//
//	alertTunerAPI(scenario, "/api/inspect?threshold=85&for=10m") -> JSON string
//
// answering exactly like the local --ui server does.
package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"syscall/js"
	"time"

	"github.com/adiac-dev/alert-tuner/internal/api"
	"github.com/adiac-dev/alert-tuner/internal/tuner"
)

func main() {
	apis := map[string]*api.API{}
	end := time.Now().UTC()

	get := func(scenario string) (*api.API, error) {
		if a, ok := apis[scenario]; ok {
			return a, nil
		}
		rep, series, err := tuner.DemoReport(scenario, end)
		if err != nil {
			return nil, err
		}
		a := api.New(&api.Data{Report: rep, Series: series})
		apis[scenario] = a
		return a, nil
	}

	fail := func(msg string) any {
		b, _ := json.Marshal(map[string]string{"error": msg})
		return string(b)
	}

	js.Global().Set("alertTunerAPI", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) != 2 {
			return fail("usage: alertTunerAPI(scenario, path)")
		}
		a, err := get(args[0].String())
		if err != nil {
			return fail(err.Error())
		}
		u, err := url.Parse(args[1].String())
		if err != nil {
			return fail(err.Error())
		}
		v, err := a.Answer(u.Path, u.Query())
		var apiErr *api.Error
		if errors.As(err, &apiErr) {
			return fail(apiErr.Msg)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return fail(err.Error())
		}
		return string(b)
	}))
	select {} // keep the Go runtime alive for callbacks
}
