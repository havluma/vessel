package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/havluma/carrier/msg"
)

// The service health check reads the subscription's Azure Service Health events (Resource Health
// API, management.azure.com with the managed identity's token; Reader or Monitoring Reader at the
// subscription is enough). An event is a finding while it is Active and touches one of the
// services the system runs on in North Europe (or Global); when it is no longer Active its key
// is not in the round, which clears it like any other key. Only Microsoft's own text is read.

// healthAPIVersion is the newest GA api-version of Microsoft.ResourceHealth (azure-rest-api-specs).
const healthAPIVersion = "2026-07-01"

// healthRegions and healthServices are what an event must touch (lower case; a service matches
// when its impactedService name contains one of these).
var (
	healthRegions  = map[string]bool{"north europe": true, "global": true}
	healthServices = []string{"container apps", "app service", "sql database", "service bus", "storage",
		"key vault", "container registry", "azure monitor", "log analytics"}
)

// healthPages caps how many nextLink pages one round follows.
const healthPages = 5

type healthEvent struct {
	Name       string `json:"name"` // the tracking id
	Properties struct {
		EventType string `json:"eventType"`
		Status    string `json:"status"`
		Title     string `json:"title"`
		Impact    []struct {
			ImpactedService string `json:"impactedService"`
			ImpactedRegions []struct {
				ImpactedRegion string `json:"impactedRegion"`
			} `json:"impactedRegions"`
		} `json:"impact"`
	} `json:"properties"`
}

// svcHealth returns one finding per Active event that touches a watched service in a watched
// region: a ServiceIssue as a ripple, a PlannedMaintenance or HealthAdvisory as a tell. A failed
// read is the one finding svchealth:error (unsure, with the status), never an error to stop on.
func (w *watcher) svcHealth(ctx context.Context) []finding {
	fail := func(why string) []finding {
		return []finding{{key: "svchealth:error", count: 1, msg: why, kind: msg.Unsure}}
	}
	tok, err := w.id.token(ctx, armResource)
	if err != nil {
		return fail(clean(err.Error()))
	}
	var fs []finding
	next := w.armAPI + "/subscriptions/" + w.sub + "/providers/Microsoft.ResourceHealth/events?api-version=" + healthAPIVersion
	for page := 0; next != "" && page < healthPages; page++ {
		req, err := http.NewRequestWithContext(ctx, "GET", next, nil)
		if err != nil {
			return fail(clean(err.Error()))
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := w.client.Do(req)
		if err != nil {
			return fail(clean(err.Error()))
		}
		var out struct {
			Value    []healthEvent `json:"value"`
			NextLink string        `json:"nextLink"`
		}
		if resp.StatusCode != 200 {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			return fail(fmt.Sprintf("service health: %d", resp.StatusCode))
		}
		err = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if err != nil {
			return fail("service health: unreadable answer")
		}
		for _, e := range out.Value {
			if f, ok := healthFinding(e); ok {
				fs = append(fs, f)
			}
		}
		next = out.NextLink
	}
	return fs
}

// healthFinding is the finding for one event, if it is Active, of a watched type, and touches a
// watched service in a watched region. Its text: service, region, title, status (at most 120).
func healthFinding(e healthEvent) (finding, bool) {
	p := e.Properties
	kind := msg.Tell
	switch p.EventType {
	case "ServiceIssue":
		kind = msg.Ripple
	case "PlannedMaintenance", "HealthAdvisory":
	default:
		return finding{}, false
	}
	if p.Status != "Active" || e.Name == "" {
		return finding{}, false
	}
	for _, im := range p.Impact {
		svc := strings.ToLower(im.ImpactedService)
		watched := false
		for _, s := range healthServices {
			watched = watched || strings.Contains(svc, s)
		}
		if !watched {
			continue
		}
		for _, r := range im.ImpactedRegions {
			if healthRegions[strings.ToLower(r.ImpactedRegion)] {
				text := []rune(im.ImpactedService + " · " + r.ImpactedRegion + " · " + strings.TrimSpace(p.Title) + " · " + p.Status)
				if len(text) > 120 {
					text = text[:120]
				}
				return finding{key: "svchealth:" + e.Name, count: 1, msg: string(text), kind: kind}, true
			}
		}
	}
	return finding{}, false
}

// subOf is the subscription id in an ARM resource id (/subscriptions/<id>/...), or "".
func subOf(id string) string {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) >= 2 && strings.EqualFold(parts[0], "subscriptions") {
		return parts[1]
	}
	return ""
}
