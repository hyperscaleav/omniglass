package storage

import (
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A series a service keeps under a record is evaluated as the component's
// own value, its observer the service's endpoint, as a value that came
// through the service reads (#3820).
func TestARoutedMarkIsTheComponentsOwnValue(t *testing.T) {
	m := seriesMark{lane: rules.LaneMetric, component: "svc", key: "participant-count", instance: "zr-1", source: "webhook"}
	got := routedMark(m, recordRoute{component: "codec", serviceName: "meetings-cloud"})
	want := seriesMark{lane: rules.LaneMetric, component: "codec", key: "participant-count", instance: "", source: "meetings-cloud/webhook"}
	if got != want {
		t.Errorf("routedMark = %+v, want %+v", got, want)
	}
}

// A mark with a route is evaluated as the component's and names the service
// it came through; a mark with none is evaluated as itself, with what the
// stored sample said came through it.
func TestEvaluatedAsFollowsTheRouteOnly(t *testing.T) {
	routed := seriesMark{lane: rules.LaneProperty, component: "svc", key: "call-state", instance: "zr-1", source: "push"}
	own := seriesMark{lane: rules.LaneProperty, component: "svc", key: "call-state", instance: "", source: "push"}
	routes := map[seriesMark]recordRoute{routed: {component: "codec", serviceName: "meetings-cloud"}}

	as, by := evaluatedAs(routed, "", routes)
	if as.component != "codec" || as.instance != "" || as.source != "meetings-cloud/push" || by != "svc" {
		t.Errorf("routed mark = %+v by %q, want the codec's own value through svc", as, by)
	}
	as, by = evaluatedAs(own, "other", routes)
	if as != own || by != "other" {
		t.Errorf("unrouted mark = %+v by %q, want itself by other", as, by)
	}
	as, by = evaluatedAs(routed, "", nil)
	if as != routed || by != "" {
		t.Errorf("mark with no routes = %+v by %q, want itself", as, by)
	}
}
