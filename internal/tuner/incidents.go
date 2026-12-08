package tuner

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"
)

// ReadIncidents parses a CSV of known incidents:
//
//	start,end,name
//	2026-11-03T14:05:00Z,2026-11-03T14:50:00Z,checkout outage
//
// The header row and the name column are optional; lines starting with # are ignored.
func ReadIncidents(r io.Reader) ([]Incident, error) {
	cr := csv.NewReader(r)
	cr.Comment = '#'
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read incidents: %w", err)
	}
	var out []Incident
	for i, rec := range recs {
		if len(rec) == 0 || (len(rec) == 1 && strings.TrimSpace(rec[0]) == "") {
			continue
		}
		if len(rec) < 2 {
			return nil, fmt.Errorf("incidents line %d: need at least start,end", i+1)
		}
		start, err1 := time.Parse(time.RFC3339, strings.TrimSpace(rec[0]))
		end, err2 := time.Parse(time.RFC3339, strings.TrimSpace(rec[1]))
		if err1 != nil || err2 != nil {
			if i == 0 && err1 != nil {
				continue // header row
			}
			return nil, fmt.Errorf("incidents line %d: times must be RFC3339, e.g. 2026-11-03T14:05:00Z", i+1)
		}
		if end.Before(start) {
			return nil, fmt.Errorf("incidents line %d: end is before start", i+1)
		}
		inc := Incident{Start: start, End: end}
		if len(rec) > 2 {
			inc.Name = strings.TrimSpace(rec[2])
		}
		out = append(out, inc)
	}
	return out, nil
}
