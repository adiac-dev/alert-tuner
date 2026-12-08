package tuner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Series is one time series returned by a range query.
type Series struct {
	Labels map[string]string
	T      []int64 // unix milliseconds
	V      []float64
}

// Key returns a stable identifier like {instance="a",job="b"}.
func (s Series) Key() string { return labelKey(s.Labels) }

func labelKey(l map[string]string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%q", k, l[k])
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// Source provides historical data for a query.
type Source interface {
	QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Series, error)
}

// HTTPSource queries a Prometheus-compatible HTTP API
// (Prometheus, Thanos, Mimir, VictoriaMetrics, ...).
type HTTPSource struct {
	BaseURL string
	Headers http.Header
	Client  *http.Client
}

// maxPoints stays under Prometheus' 11,000 points-per-series limit.
const maxPoints = 10000

func (h *HTTPSource) QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Series, error) {
	if step <= 0 {
		return nil, fmt.Errorf("step must be positive")
	}
	merged := map[string]*Series{}
	var order []string
	chunk := step * time.Duration(maxPoints-1)
	for s := start; !s.After(end); {
		e := s.Add(chunk)
		if e.After(end) {
			e = end
		}
		part, err := h.queryOnce(ctx, query, s, e, step)
		if err != nil {
			return nil, err
		}
		for _, ps := range part {
			k := ps.Key()
			m, ok := merged[k]
			if !ok {
				cp := ps
				merged[k] = &cp
				order = append(order, k)
				continue
			}
			m.T = append(m.T, ps.T...)
			m.V = append(m.V, ps.V...)
		}
		s = e.Add(step)
	}
	out := make([]Series, 0, len(order))
	for _, k := range order {
		out = append(out, *merged[k])
	}
	return out, nil
}

type promResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func (h *HTTPSource) queryOnce(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Series, error) {
	u, err := url.Parse(strings.TrimRight(h.BaseURL, "/") + "/api/v1/query_range")
	if err != nil {
		return nil, fmt.Errorf("invalid Prometheus URL: %w", err)
	}
	form := url.Values{}
	form.Set("query", query)
	form.Set("start", strconv.FormatFloat(float64(start.UnixMilli())/1000, 'f', 3, 64))
	form.Set("end", strconv.FormatFloat(float64(end.UnixMilli())/1000, 'f', 3, 64))
	form.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, vs := range h.Headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if u.User != nil {
		pw, _ := u.User.Password()
		req.SetBasicAuth(u.User.Username(), pw)
	}
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query Prometheus: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var pr promResponse
	if err := json.Unmarshal(body, &pr); err != nil {
		snippet := string(body)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, fmt.Errorf("unexpected response (HTTP %d): %s", resp.StatusCode, snippet)
	}
	if pr.Status != "success" {
		return nil, fmt.Errorf("prometheus error (%s): %s", pr.ErrorType, pr.Error)
	}
	if pr.Data.ResultType != "matrix" {
		return nil, fmt.Errorf("expected a range vector result, got %q", pr.Data.ResultType)
	}
	out := make([]Series, 0, len(pr.Data.Result))
	for _, r := range pr.Data.Result {
		s := Series{Labels: r.Metric, T: make([]int64, 0, len(r.Values)), V: make([]float64, 0, len(r.Values))}
		for _, pt := range r.Values {
			ts, ok := pt[0].(float64)
			if !ok {
				return nil, fmt.Errorf("bad timestamp in response")
			}
			vs, ok := pt[1].(string)
			if !ok {
				return nil, fmt.Errorf("bad value in response")
			}
			v, err := parsePromFloat(vs)
			if err != nil {
				return nil, err
			}
			s.T = append(s.T, int64(math.Round(ts*1000)))
			s.V = append(s.V, v)
		}
		out = append(out, s)
	}
	return out, nil
}

func parsePromFloat(s string) (float64, error) {
	switch s {
	case "NaN":
		return math.NaN(), nil
	case "+Inf", "Inf":
		return math.Inf(1), nil
	case "-Inf":
		return math.Inf(-1), nil
	}
	return strconv.ParseFloat(s, 64)
}
