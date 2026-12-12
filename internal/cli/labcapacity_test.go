package cli

import (
	"strings"
	"testing"
	"time"
)

func TestLabCapacityDefaults(t *testing.T) {
	cmd := newLabCapacityCmd()
	if err := cmd.ParseFlags([]string{"--systems", "0"}); err != nil {
		t.Fatal(err)
	}
	o := labCapacityOptsFrom(cmd)
	if o.attach {
		t.Fatal("--systems 0 brings up an install with no systems; it is not an attach")
	}
	if o.scenario != "university" {
		t.Fatalf("scenario %q", o.scenario)
	}
	if o.warmup != 10*time.Minute || o.window != 30*time.Minute || o.every != 30*time.Second {
		t.Fatalf("defaults %+v", o)
	}
	if err := o.check(); err != nil {
		t.Fatal(err)
	}
	cmd = newLabCapacityCmd()
	_ = cmd.ParseFlags(nil)
	if o := labCapacityOptsFrom(cmd); !o.attach || o.check() != nil {
		t.Fatalf("no --systems reads the running lab: %+v", o)
	}
}

func TestLabCapacityCheck(t *testing.T) {
	ok := labCapacityOpts{systems: 10, scenario: "university", warmup: time.Minute, window: 2 * time.Minute, every: 30 * time.Second}
	if err := ok.check(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*labCapacityOpts){
		"--systems": func(o *labCapacityOpts) { o.systems = -1 },
		"--warmup":  func(o *labCapacityOpts) { o.warmup = -1 },
		"--every":   func(o *labCapacityOpts) { o.every = 0 },
		"--window":  func(o *labCapacityOpts) { o.window = 10 * time.Second },
		"--image":   func(o *labCapacityOpts) { o.attach = true; o.image = "x" },
	}
	for flag, mutate := range cases {
		o := ok
		mutate(&o)
		if err := o.check(); err == nil || !strings.Contains(err.Error(), flag) {
			t.Errorf("%s: err = %v", flag, err)
		}
	}
}
