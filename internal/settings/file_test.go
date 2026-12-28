package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSettings(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// refusal loads body as a settings file, expects it refused, and returns the
// message and the file's path.
func refusal(t *testing.T, body string) (string, string) {
	t.Helper()
	path := writeSettings(t, body)
	doc, err := LoadFile(path)
	if err == nil {
		t.Fatalf("LoadFile accepted %q as %v", body, doc)
	}
	return err.Error(), path
}

// One case per row of the table in #4193, and the other shapes of the same
// mistake.
func TestLoadFileRefusesABadValue(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"negative window", "retention: {metric_days: -5}", "retention.metric_days: expected number >= 1"},
		{"window under the fold", "retention: {metric_days: 2}", "retention.metric_days: the metric lane's window of 2 days is under the 3-day minimum"},
		{"word for a number", "collection: {report_seconds: banana}", "collection.report_seconds: expected integer"},
		{"fraction for a whole number", "collection: {report_seconds: 30.5}", "collection.report_seconds: expected integer"},
		{"not in the list", "ui: {theme: purple}", `ui.theme: expected value to be one of "omniglass-dark, omniglass-light"`},
		{"outbox plan limit", "capacity: {plan_limit: {max_utilization: {outbox: 0.5}}}", "capacity.plan_limit: max_utilization cannot name outbox"},
		{"unknown queue", "capacity: {plan_limit: {max_utilization: {nope: 0.5}}}", `capacity.plan_limit: max_utilization names "nope", which is not a measured queue`},
		{"wrong type inside a setting", "capacity: {plan_limit: {max_systems: many}}", "capacity.plan_limit: max_systems: expected integer"},
		{"unknown key", "ui: {thme: omniglass-light}", "ui.thme: there is no setting with this name"},
		{"capitals in a nested key", "capacity: {plan_limit: {Max_Utilization: {outbox: 0.5}}}", "capacity.plan_limit: max_utilization cannot name outbox"},
		{"document after a document end", "ui: {theme: omniglass-light}\n---\n---\nui: {theme: purple}", "holds more than one YAML document"},
		{"unknown section", "retension: {metric_days: 5}", "retension: there is no settings section with this name"},
		{"misspelled section with a value", "retension: 5", "retension: there is no settings section with this name"},
		{"no value", "retention:\n  metric_days:", "retention.metric_days: has no value"},
		{"no value inside a setting", "agent: {roles: {viewer: {read: null}}}", "agent.roles: a name under it has no value"},
		{"section that is not a set", "retention: 5", "retention: must be a set of settings"},
		{"file that is not a set", "- retention", "the file must be a set of sections"},
		{"not finite", "database: {slow_query_ms: .nan}", "database.slow_query_ms: is not a value a setting can hold"},
		{"second document", "ui: {theme: omniglass-light}\n---\nui: {theme: purple}", "holds more than one YAML document"},
		{"not YAML", "ui: {theme: omniglass-light", "is not valid YAML or JSON"},
		{"name written twice", "ui: {theme: omniglass-light}\nui: {theme: omniglass-dark}", "the same name is written twice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, path := refusal(t, tc.body)
			if !strings.Contains(msg, path+": ") || !strings.Contains(msg, tc.want) {
				t.Errorf("message = %q, want the path %q and %q", msg, path, tc.want)
			}
		})
	}
}

// Every bad value is listed at once, each on its own line with the path.
func TestLoadFileListsEveryBadValue(t *testing.T) {
	msg, path := refusal(t, `
retention: {metric_days: -5, log_info_days: 0}
collection: {report_seconds: banana}
ui: {theme: purple, thme: x}
capacity: {plan_limit: {max_utilization: {outbox: 0.5, nope: 1}, max_systems: 0}}
notification: {egress_allow: ["bad entry", "ok.example.com", "also/bad"]}
nosuch: {a: 1}
`)
	want := []string{
		"retention.metric_days:", "retention.log_info_days:", "collection.report_seconds:",
		"ui.theme:", "ui.thme:", "max_utilization cannot name outbox", `names "nope"`, "max_systems: expected number >= 1",
		"notification.egress_allow: entry 1 ", "notification.egress_allow: entry 3 ", "nosuch:",
	}
	var lines []string
	for _, l := range strings.Split(msg, "\n") {
		if strings.HasPrefix(l, path+": ") {
			lines = append(lines, l)
		}
	}
	if len(lines) != len(want) {
		t.Errorf("got %d problem lines, want %d:\n%s", len(lines), len(want), msg)
	}
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Errorf("message lacks %q:\n%s", w, msg)
		}
	}
}

// A value is never printed: it may be a secret, or a secret typed where
// another setting goes.
func TestLoadFileNeverPrintsAValue(t *testing.T) {
	const secret = "hunter2sekrit"
	for name, body := range map[string]string{
		"comma for colon":  "assistant: {key_secret, " + secret + "}",
		"wrong type":       "sso: {client_secret: [" + secret + "]}",
		"not in the list":  "assistant: {provider: " + secret + "}",
		"address list":     `notification: {egress_allow: ["https://u:` + secret + `@host"]}`,
		"section scalar":   "assistant: " + secret,
		"file scalar":      secret,
		"no space":         "assistant: {key_secret:" + secret + "}",
		"alias":            "assistant: {key_secret: *" + secret + "}",
		"tag":              "database: {slow_query_ms: !!int " + secret + "}",
		"policy":           "agent: {tools: {get-alarm: " + secret + "}}",
		"unknown property": "capacity: {plan_limit: {max_system: " + secret + "}}",
		"syntax":           "assistant:\n  provider: none\n  key_secret:" + secret + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if msg, _ := refusal(t, body); strings.Contains(msg, secret) {
				t.Errorf("message prints the value: %q", msg)
			}
		})
	}
}

func TestLoadFileAcceptsAGoodFile(t *testing.T) {
	for _, body := range []string{
		"", "# nothing set\n", "retention:\n", "---\nui: {theme: omniglass-light}\n", "ui: {theme: omniglass-light}\n---\n", "ui: {}\n---\n# the end\n",
		`{"retention": {"metric_days": 30}, "label": {"acronyms": ["AV"]}}`,
		"capacity: {plan_limit: {max_utilization: {ingest: 0.9}, max_systems: 500}}\nagent: {tools: {get-alarm: never}, roles: {viewer: {read: ask}}}\nnotification: {egress_allow: [10.0.0.0/8, chat.corp.example]}\n",
	} {
		if _, err := LoadFile(writeSettings(t, body)); err != nil {
			t.Errorf("good file %q refused: %v", body, err)
		}
	}
}

// The environment goes through the same check, and lists every bad variable.
func TestLoadEnvListsEveryBadVariable(t *testing.T) {
	_, err := LoadEnv([]string{
		"OMNIGLASS_SETTING__RETENTION__METRIC_DAYS=-5",
		"OMNIGLASS_SETTING__COLLECTION__REPORT_SECONDS=banana",
		"OMNIGLASS_SETTING__ASSISTANT__PROVIDER=purple",
		"OMNIGLASS_SETTING__NOPE__X=1",
	})
	if err == nil {
		t.Fatal("LoadEnv accepted bad values")
	}
	for _, want := range []string{
		"OMNIGLASS_SETTING__RETENTION__METRIC_DAYS", "expected number >= 1",
		"OMNIGLASS_SETTING__COLLECTION__REPORT_SECONDS", "OMNIGLASS_SETTING__NOPE__X",
		"OMNIGLASS_SETTING__ASSISTANT__PROVIDER", "expected value to be one of",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%s", want, err)
		}
	}
}

// The example settings the repo ships pass the check.
func TestShippedEnvExamplePasses(t *testing.T) {
	b, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(strings.TrimLeft(l, "# "))
		if strings.HasPrefix(l, EnvPrefix) && !strings.Contains(l, "<") {
			env = append(env, l)
		}
	}
	if len(env) == 0 {
		t.Fatal(".env.example names no setting")
	}
	if _, err := LoadEnv(env); err != nil {
		t.Errorf(".env.example: %v", err)
	}
}

// A name with no value is never shown.
func TestLoadFileNeverShowsANameWithNoValue(t *testing.T) {
	const typed = "hunter2-my-key"
	for name, tc := range map[string]struct{ body, want string }{
		"under a setting":       {"sso: {client_secret: {" + typed + "}}", "sso.client_secret: a name under it has no value (name not shown)"},
		"under a typed setting": {"capacity: {plan_limit: {" + typed + "}}", "capacity.plan_limit: a name under it has no value (name not shown)"},
		"under a map":           {"agent: {tools: {" + typed + ": }}", "agent.tools: a name under it has no value (name not shown)"},
		"at the top, braces":    {"{" + typed + "}", "a name with no value is not a settings section (name not shown)"},
		"at the top, a colon":   {typed + ":", "a name with no value is not a settings section (name not shown)"},
	} {
		t.Run(name, func(t *testing.T) {
			msg, path := refusal(t, tc.body)
			if strings.Contains(msg, typed) || !strings.Contains(msg, path+": "+tc.want) {
				t.Errorf("message = %q, want %q and no typed name", msg, tc.want)
			}
		})
	}
}

// A file that is valid JSON is read as JSON, which the YAML parser does not
// fully cover, with the same number types as YAML gives.
func TestLoadFileReadsJSON(t *testing.T) {
	body := `{"notification": {"console_url": "https:\/\/x.example.com", "mail_from": "\ud83d\udd14 <a@example.com>"},
	  "retention": {"metric_days": 30}, "capacity": {"plan_limit": {"max_utilization": {"ingest": 0.5}}}}`
	for _, b := range []string{body, "\ufeff" + body} {
		doc, err := LoadFile(writeSettings(t, b))
		if err != nil {
			t.Fatalf("valid JSON refused: %v", err)
		}
		if got := doc["notification"]["console_url"]; got != "https://x.example.com" {
			t.Errorf("console_url = %q", got)
		}
		if got := doc["notification"]["mail_from"]; got != "\U0001F514 <a@example.com>" {
			t.Errorf("mail_from = %q", got)
		}
		if got := doc["retention"]["metric_days"]; got != 30 {
			t.Errorf("metric_days = %T(%v), want int(30)", got, got)
		}
	}
}

func TestLoadFileRefusesAJSONNameWrittenTwice(t *testing.T) {
	msg, _ := refusal(t, "{\"ui\": {\"theme\": \"omniglass\\/x\",\n\"theme\": \"omniglass-dark\"}}")
	if !strings.Contains(msg, "the same name is written twice (line 2)") {
		t.Errorf("message = %q", msg)
	}
}

// YAML reads an unquoted date as a time, which would be served as other text.
func TestLoadFileRefusesAnUnquotedDate(t *testing.T) {
	for _, body := range []string{"sso: {client_secret: 2026-12-28}", "label: {acronyms: [AV, 2026-12-28]}"} {
		if msg, _ := refusal(t, body); !strings.Contains(msg, "is read as a date: put it in quotes") {
			t.Errorf("%q: message = %q", body, msg)
		}
	}
	doc, err := LoadFile(writeSettings(t, `sso: {client_secret: "2026-12-28"}`))
	if err != nil || doc["sso"]["client_secret"] != "2026-12-28" {
		t.Errorf("quoted date: %v, %v", doc, err)
	}
}

// A name with no value is never shown, at any depth.
func TestLoadFileNeverShowsANameWithNoValueAtAnyDepth(t *testing.T) {
	const typed = "hunter2-my-key"
	for name, body := range map[string]string{
		"braces":            "sso: {client_secret: {" + typed + ": {a}}}",
		"indented":          "sso:\n  client_secret:\n    " + typed + ":\n      a:\n",
		"json":              `{"sso": {"client_secret": {"` + typed + `": {"a": null}}}}`,
		"deeper":            "sso: {client_secret: {" + typed + ": {" + typed + ": {a}}}}",
		"under a section":   "assistant: {" + typed + ": {a}}",
		"a section":         typed + ": {a: {b}}",
		"under a field":     "capacity: {plan_limit: {" + typed + ": {a}}}",
		"under a queue map": "capacity: {plan_limit: {max_utilization: {" + typed + ": {a}}}}",
		"under a map":       "agent: {tools: {" + typed + ": {a}}}",
		"under a role map":  "agent: {roles: {" + typed + ": {a}}}",
		"not a name key":    "assistant: {" + typed + ": {12345}}",
	} {
		t.Run(name, func(t *testing.T) {
			if msg, _ := refusal(t, body); strings.Contains(msg, typed) {
				t.Errorf("message shows the name: %q", msg)
			}
		})
	}
}

func TestLoadFileGivesTheLineOfAMissingValue(t *testing.T) {
	for body, want := range map[string]string{
		"retention:\n  log_info_days: 5\n  metric_day:\n":               "is not a setting here (name not shown) (line 3)",
		"retention:\n  metric_days:\n":                                  "retention.metric_days: has no value: give it one, or remove the line (line 2)",
		"ui: {}\nretension:\n":                                          "is not a settings section (name not shown) (line 2)",
		"capacity:\n  plan_limit:\n    max_utilization:\n      nope:\n": "a name under it has no value (name not shown) (line 4)",
	} {
		if msg, _ := refusal(t, body); !strings.Contains(msg, want) {
			t.Errorf("%q: message = %q, want %q", body, msg, want)
		}
	}
}

// Quoting a date only helps where the setting takes text.
func TestLoadFileDoesNotSayToQuoteADateForANumber(t *testing.T) {
	for _, body := range []string{"retention: {metric_days: 2026-12-28}", "capacity: {plan_limit: {max_systems: 2026-12-28}}"} {
		msg, _ := refusal(t, body)
		if !strings.Contains(msg, "is read as a date, which this setting does not take") || strings.Contains(msg, "quotes") {
			t.Errorf("%q: message = %q", body, msg)
		}
	}
}

// A setting's own name is always shown, whatever is beside it.
func TestLoadFileShowsASettingsOwnName(t *testing.T) {
	for body, want := range map[string]string{
		"label: {acronyms: {}}":            "label.acronyms: expected array",
		"collection: {report_seconds: {}}": "collection.report_seconds: expected integer",
	} {
		if msg, _ := refusal(t, body); !strings.Contains(msg, want) {
			t.Errorf("%q: message = %q, want %q", body, msg, want)
		}
	}
}
