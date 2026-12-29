package settings

import (
	"strings"
	"testing"
)

// A message shows only the settings' own names.
func TestLoadFileShowsOnlyItsOwnNames(t *testing.T) {
	const mark = "hunter2-my-key"
	places := map[string]string{
		"top":           "{%s}",
		"section":       "assistant: {%s}",
		"setting":       "sso: {client_secret: {%s}}",
		"tools":         "agent: {tools: {%s}}",
		"roles":         "agent: {roles: {%s}}",
		"role":          "agent: {roles: {viewer: {%s}}}",
		"plan limit":    "capacity: {plan_limit: {%s}}",
		"queues":        "capacity: {plan_limit: {max_utilization: {%s}}}",
		"inside a list": "label: {acronyms: [{%s}]}",
	}
	shapes := []string{
		"M", "M: ", "M: {a}", "M: [null]", "M: []", "M: {}", "M: [a]", "M: x", "M: 1", "M: -1", "M: {a: b}",
		"M: {12345}", "M: 2026-12-28", "M: .nan", `"[M]": x`, `"[M]": `, `"M.M": x`, `"M.M": `, `"M:x": 1`,
		"M: {M: {M}}", "12345: M, M: 1", "M: 1, M: 2", "? [M] : x", "M: *M", "M: !!int M", "<<: {M: 1}",
	}
	for place, form := range places {
		for _, shape := range shapes {
			body := strings.Replace(form, "%s", strings.ReplaceAll(shape, "M", mark), 1)
			for _, b := range []string{body, strings.ReplaceAll(body, mark, strings.ToUpper(mark))} {
				if _, err := LoadFile(writeSettings(t, b)); err != nil {
					_, problems, _ := strings.Cut(err.Error(), "settings.yaml: ")
					if strings.Contains(strings.ToLower(problems), mark) {
						t.Errorf("%s, %q shows the name: %s", place, b, problems)
					}
				}
			}
		}
	}
	for _, b := range []string{
		`{"` + mark + `": 1}`, `{"assistant": {"` + mark + `": [null]}}`, `{"agent": {"tools": {"` + mark + `": 1}}}`,
		`{"ui": {"` + mark + `": 1, "` + mark + `": 2}}`, `{"ui": {"` + mark + `" 1}}`,
	} {
		if msg, _ := refusal(t, b); strings.Contains(msg, mark) {
			t.Errorf("%q shows the name: %s", b, msg)
		}
	}
}

func TestLoadFileNamesTheLineAndTheNearSetting(t *testing.T) {
	for body, want := range map[string]string{
		"assistant:\n  provider: none\n\n  modle: x\n":                      "assistant: line 4 is not a setting here, did you mean model?",
		"ui: {}\nretension:\n":                                              "line 2 is not a settings section, did you mean retention?",
		"ui:\n  Theme: x\n":                                                 "ui: line 2 is not a setting here, did you mean theme?",
		"ui:\n  zzzzzz: x\n":                                                "ui: line 2 is not a setting here",
		"capacity:\n  plan_limit:\n    max_system: 2\n":                     "capacity.plan_limit: line 3 is not a setting here, did you mean max_systems?",
		"capacity:\n  plan_limit:\n    max_utilization:\n      ingset: 1\n": "capacity.plan_limit: max_utilization: line 4 is not a measured queue, did you mean ingest?",
		"agent:\n  tools:\n    get-alarm: sometimes\n":                      "agent.tools: line 3: a tool's policy must be always, ask or never",
		"retention:\n  metric_days:\n":                                      "retention.metric_days: has no value: give it one, or remove the line (line 2)",
		"agent:\n  roles:\n    viewer:\n      read:\n":                      "agent.roles: line 4 has no value: give it one, or remove the line",
		"{\n\"ui\": {\"thme\": \"a\\/b\"}}":                                 "ui: line 2 is not a setting here",
	} {
		if msg, _ := refusal(t, body); !strings.Contains(msg, want) {
			t.Errorf("%q: message = %q, want %q", body, msg, want)
		}
	}
}

func TestLoadFileSaysWhereAFileCannotBeRead(t *testing.T) {
	missingComma := "{\n" + strings.Repeat("\n", 20) + "\"ui\": {\"theme\": \"a\"\n\"default_landing\": \"/\"}\n}"
	if msg, _ := refusal(t, missingComma); !strings.Contains(msg, "is not valid YAML or JSON (near line 23)") {
		t.Errorf("message = %q", msg)
	}
	if msg, _ := refusal(t, "ui:\n  theme: a\n\tdefault_landing: /\n"); !strings.Contains(msg, "(near line ") {
		t.Errorf("message = %q", msg)
	}
}
