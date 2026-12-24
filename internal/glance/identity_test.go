package glance_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/glance"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

func listed(at int) valueorigin.IdentityPlace {
	return valueorigin.IdentityPlace{By: "codec-web", At: at}
}

func reports(key, value string, at valueorigin.IdentityPlace) storage.EffectiveProperty {
	return storage.EffectiveProperty{PropertyTypeName: key, Identity: at, Reconciliation: &storage.PropertyReconciliation{
		Is: raw(value), Whole: &storage.WholeReading{Value: raw(value), Origin: polled("codec-web", 0, time.Minute)}}}
}

func typed(key, value string, at valueorigin.IdentityPlace) storage.EffectiveProperty {
	return storage.EffectiveProperty{PropertyTypeName: key, Identity: at, IsSet: true, SetValue: raw(value), Value: raw(value), ValueOrigin: valueorigin.Declared()}
}

func raw(v string) json.RawMessage { b, _ := json.Marshal(v); return b }

func names(ids []glance.Identifier) []string {
	out := []string{}
	for _, i := range ids {
		out = append(out, i.Key+"="+string(i.Value))
	}
	return out
}

// What a driver lists shows in the order it lists it, whichever lane a key is
// on, and a value nobody listed stays on Telemetry.
func TestIdentifyKeepsTheDriversOrder(t *testing.T) {
	got := glance.Identify(
		[]storage.EffectiveProperty{
			reports("firmware-version", "1.2", valueorigin.IdentityPlace{}),
			reports("hostname", "bar-1", listed(3)),
			reports("serial-number", "SN1", listed(1)),
		},
		[]storage.EffectiveMetric{{MetricTypeName: "unit-number", IsSampled: true, InstanceCount: 1, Value: json.RawMessage(`4`), Identity: listed(2)}},
	)
	if want := []string{`serial-number="SN1"`, `unit-number=4`, `hostname="bar-1"`}; !eq(names(got), want) {
		t.Fatalf("identity %v, want %v", names(got), want)
	}
	if got[0].Lane != "property" || got[1].Lane != "metric" || got[0].Origin.Driver != "codec-web" {
		t.Errorf("each names its lane and where its value came from: %+v", got)
	}
}

// A serial number someone typed shows, and so does the one the device reports
// when it is another: a typed value must never hide what is on the box.
func TestIdentifyShowsATypedValueAndADifferentReportedOne(t *testing.T) {
	p := typed("serial-number", "SN-1183", listed(1))
	p.Reconciliation = &storage.PropertyReconciliation{Whole: &storage.WholeReading{Value: raw("SN-5D36"), Drift: true, Origin: polled("codec-web", 0, time.Minute)}}
	got := glance.Identify([]storage.EffectiveProperty{p}, nil)
	if len(got) != 1 || string(got[0].Value) != `"SN-1183"` || string(got[0].Reported) != `"SN-5D36"` {
		t.Fatalf("identity %+v, want the typed value and the reported one", got)
	}
	if got[0].Origin.Kind != valueorigin.KindDeclared || got[0].ReportedOrigin.Driver != "codec-web" {
		t.Errorf("each value has its own source: %+v", got[0])
	}
	p.Reconciliation.Whole.Value, p.Reconciliation.Whole.Drift = raw("SN-1183"), false
	if got := glance.Identify([]storage.EffectiveProperty{p}, nil); got[0].Reported != nil {
		t.Errorf("the same value is not said twice: %s", got[0].Reported)
	}
}

// A driver's key counts when the value was typed and nothing has reported it.
func TestIdentifyShowsAListedKeySomeoneTyped(t *testing.T) {
	got := glance.Identify([]storage.EffectiveProperty{typed("serial-number", "SN1", listed(2)), reports("hostname", "bar-1", listed(1))}, nil)
	if want := []string{`hostname="bar-1"`, `serial-number="SN1"`}; !eq(names(got), want) {
		t.Fatalf("identity %v, want %v", names(got), want)
	}
}

// With no list, or a list nothing has a value for, the serial number and the
// MAC address stand in, typed or reported.
func TestIdentifyFallsBackToSerialNumberAndMACAddress(t *testing.T) {
	none := valueorigin.IdentityPlace{}
	got := glance.Identify([]storage.EffectiveProperty{
		reports("mac-address", "02:00", none), reports("hostname", "bar-1", none), typed("serial-number", "SN1", none),
	}, nil)
	if want := []string{`serial-number="SN1"`, `mac-address="02:00"`}; !eq(names(got), want) {
		t.Fatalf("identity %v, want %v", names(got), want)
	}
	if got := glance.Identify(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("nothing to say reads as an empty list: %#v", got)
	}
}

// A default is the same on every component of a product, so it tells none
// apart; nor does an empty value, nor a key held once per port.
func TestIdentifyLeavesOutWhatTellsNothingApart(t *testing.T) {
	def := storage.EffectiveProperty{PropertyTypeName: "serial-number", Identity: listed(1), Value: raw("unknown"), DefaultValue: raw("unknown"), ValueOrigin: valueorigin.Default()}
	ports := storage.EffectiveProperty{PropertyTypeName: "mac-address", Identity: listed(3), Reconciliation: &storage.PropertyReconciliation{Is: raw("02:01"), IsInstance: "ge1"}}
	many := storage.EffectiveMetric{MetricTypeName: "unit-number", Identity: listed(4), IsSampled: true, InstanceCount: 2, Instance: "a", Value: json.RawMessage(`1`)}
	if got := glance.Identify([]storage.EffectiveProperty{def, reports("hostname", "", listed(2)), ports}, []storage.EffectiveMetric{many}); len(got) != 0 {
		t.Fatalf("identity %v, want none", names(got))
	}
}
