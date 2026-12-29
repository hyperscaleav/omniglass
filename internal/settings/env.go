package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// EnvPrefix is the prefix every env-set setting variable carries. The two
// underscores after SETTING are the namespace delimiter; the two underscores
// between namespace and key keep an identifier with its own underscore
// (key_secret) unambiguous. The convention is the ASP.NET / Dynaconf one,
// chosen so a Helm chart's extraEnv list can supply one key per entry.
const EnvPrefix = "OMNIGLASS_SETTING__"

// EnvSep separates path segments inside an env name. Doubled, so an identifier
// may itself contain a single underscore.
const EnvSep = "__"

// ErrEnvUnknownKey, ErrEnvProfileNamespace and ErrEnvBadValue are the
// classified boot failures LoadEnv returns, wrapped by the full message the
// server prints. A variable name is always in the message; a value never is
// (it may be a secret bare name or a URL that should not reach the log).
var (
	ErrEnvUnknownKey        = errors.New("names no setting")
	ErrEnvProfileNamespace  = errors.New("profile-domain namespaces cannot be set by environment")
	ErrEnvBadValue          = errors.New("value does not parse")
	ErrEnvMalformedVariable = errors.New("variable name does not parse")
)

// LoadEnv parses the env settings layer out of a process environment. Each
// recognized variable (OMNIGLASS_SETTING__<NAMESPACE>__<KEY>=<value>) sets one
// leaf of the Settings struct: the namespace lowercases to its json name, the
// key likewise, and the value coerces through the key's reflected Go type
// (string as-is, bool/number parsed, list split on commas as the default tag
// is). A variable that names a profile-domain namespace, an unknown key, or a
// value that will not parse fails with the variable's NAME; the value is
// never quoted because it may be a bare secret name or a URL. Every bad
// variable is reported, one line each.
//
// Every platform-domain key is settable, assistant.base_url and key_secret and
// the mail relay's included. The secret:bind gate on those keys judges an API
// caller moving a credential's destination; the env layer, like the settings
// file, is the deployment's own, and whoever sets the server's environment
// already sets OMNIGLASS_ENCRYPTION_KEY and OMNIGLASS_DSN, so holds every
// sealed secret the gate protects (ADR-2223).
//
// env is a list of KEY=VALUE strings, as os.Environ returns. Variables that do
// not start with the prefix are ignored.
func LoadEnv(env []string) (Doc, error) {
	namespaces := indexNamespaces()
	fieldsByNS := indexSettingFields()
	out := Doc{}
	var bad []error
	for _, entry := range slices.Sorted(slices.Values(env)) {
		name, value, ok := splitEnv(entry)
		if !ok || !strings.HasPrefix(name, EnvPrefix) {
			continue
		}
		tail := strings.TrimPrefix(name, EnvPrefix)
		// Exactly one double-underscore separates the namespace from the key.
		// A name with no separator, or more than two segments, is ill-formed.
		idx := strings.Index(tail, EnvSep)
		if idx < 0 || idx == 0 || idx == len(tail)-len(EnvSep) {
			bad = append(bad, fmt.Errorf("settings: %s: %w (expected %s<NAMESPACE>__<KEY>)", name, ErrEnvMalformedVariable, EnvPrefix))
			continue
		}
		ns := strings.ToLower(tail[:idx])
		key := strings.ToLower(tail[idx+len(EnvSep):])
		if strings.Contains(key, EnvSep) {
			bad = append(bad, fmt.Errorf("settings: %s: %w (key contains %q; a nested key is not a setting path)", name, ErrEnvMalformedVariable, EnvSep))
			continue
		}
		nsDecl, ok := namespaces[ns]
		if !ok {
			bad = append(bad, fmt.Errorf("settings: %s: %w (unknown namespace %q)", name, ErrEnvUnknownKey, ns))
			continue
		}
		if nsDecl.Domain != "platform" {
			bad = append(bad, fmt.Errorf("settings: %s: %w (%q is a %s-domain namespace)", name, ErrEnvProfileNamespace, ns, nsDecl.Domain))
			continue
		}
		field, ok := fieldsByNS[ns][key]
		if !ok {
			bad = append(bad, fmt.Errorf("settings: %s: %w (%q has no key %q)", name, ErrEnvUnknownKey, ns, key))
			continue
		}
		coerced, err := coerceEnvValue(value, field.Type)
		if err != nil {
			bad = append(bad, fmt.Errorf("settings: %s: %w (%s)", name, ErrEnvBadValue, err))
			continue
		}
		if err := validateEnvValue(ns, key, coerced); err != nil {
			bad = append(bad, fmt.Errorf("settings: %s: %w (%s)", name, ErrEnvBadValue, err))
			continue
		}
		if out[ns] == nil {
			out[ns] = map[string]any{}
		}
		out[ns][key] = coerced
	}
	if len(bad) > 0 {
		return nil, errors.Join(bad...)
	}
	return out, nil
}

// validateEnvValue holds an env value to the same declared constraints a
// console patch and the settings file meet (enum, range, the per-key value
// checks), so a value the console would refuse cannot enter the cascade from
// the environment. The value goes through JSON first, the shape a patch has.
// The message never carries the raw value.
func validateEnvValue(ns, key string, coerced any) error {
	v, err := jsonShape(coerced)
	if err != nil {
		return err
	}
	var said []string
	for _, p := range problems(ns, map[string]any{key: v}) {
		said = append(said, p.Plain)
	}
	if len(said) > 0 {
		return errors.New(strings.Join(said, "; "))
	}
	return nil
}

// jsonShape is a decoded value as a JSON patch would carry it (every number a
// float64), the shape the check reads.
func jsonShape(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, errors.New("is not a value a setting can hold")
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, errors.New("is not a value a setting can hold")
	}
	return out, nil
}

// splitEnv is os.LookupEnv's split applied to an Environ entry: the KEY=VALUE
// pair, or false if the entry has no equals (which the C runtime does not
// emit but Go's testing shim can).
func splitEnv(entry string) (string, string, bool) {
	i := strings.IndexByte(entry, '=')
	if i < 0 {
		return "", "", false
	}
	return entry[:i], entry[i+1:], true
}

// indexNamespaces is Namespaces() keyed by the lowercase json name, so a
// variable's lower-cased segment looks up the declared namespace directly.
func indexNamespaces() map[string]Namespace {
	out := map[string]Namespace{}
	for _, ns := range Namespaces() {
		out[ns.Name] = ns
	}
	return out
}

// indexSettingFields indexes every namespace's leaf fields by their json name,
// so a variable's key segment looks up the struct field whose type and parser
// it coerces through. It walks the whole Settings struct, profile-domain
// namespaces included, because it reflects the struct as it is; it is NOT
// the guard against profile keys. That guard is the namespace domain check in
// LoadEnv (nsDecl.Domain != "platform"), which refuses a profile-namespace
// variable before this index is consulted. Keep that check.
func indexSettingFields() map[string]map[string]reflect.StructField {
	out := map[string]map[string]reflect.StructField{}
	t := reflect.TypeOf(Settings{})
	for i := 0; i < t.NumField(); i++ {
		nsField := t.Field(i)
		nsName := jsonName(nsField)
		fields := map[string]reflect.StructField{}
		nsType := nsField.Type
		for j := 0; j < nsType.NumField(); j++ {
			f := nsType.Field(j)
			fields[jsonName(f)] = f
		}
		out[nsName] = fields
	}
	return out
}

// EnvSettingFact is one settable key rendered into the env-var reference
// (#2223): the variable name an operator sets, its one-line doc (the key's
// doc tag on Settings), and the default when the key has one. Scope is
// always the server and family is always OMNIGLASS_SETTING__; the generator
// fills those in. Profile-domain keys are excluded, since a profile key is
// per-person and has no meaning as a process environment.
type EnvSettingFact struct {
	Key     string
	Default string
	Doc     string
}

// EnvSettingFacts reflects one fact per settable key off the Settings struct,
// so the env-var reference carries one row per platform-domain leaf the env
// layer accepts (a scalar or a list of scalars; see envSettable). The
// variable name is the struct's shape translated into the double-underscore
// convention: namespace json name, then the key's. Walked in struct order so
// the reference reads namespace by namespace.
func EnvSettingFacts() []EnvSettingFact {
	var out []EnvSettingFact
	t := reflect.TypeOf(Settings{})
	for i := 0; i < t.NumField(); i++ {
		nsField := t.Field(i)
		ns := jsonName(nsField)
		domain := namespaceDomain(nsField.Tag.Get("settings"))
		if domain != "platform" {
			continue
		}
		nsType := nsField.Type
		for j := 0; j < nsType.NumField(); j++ {
			f := nsType.Field(j)
			if !envSettable(f.Type) {
				// A map or struct key is refused by coerceEnvValue, so the
				// reference must not list a variable that fails the boot.
				continue
			}
			key := jsonName(f)
			name := EnvPrefix + strings.ToUpper(ns) + EnvSep + strings.ToUpper(key)
			out = append(out, EnvSettingFact{
				Key:     name,
				Default: f.Tag.Get("default"),
				Doc:     f.Tag.Get("doc"),
			})
		}
	}
	return out
}

// namespaceDomain parses the settings tag ("profile" or "platform", with
// optional ",client") to just its domain token.
func namespaceDomain(tag string) string {
	for _, tok := range strings.Split(tag, ",") {
		switch tok {
		case "platform", "profile":
			return tok
		}
	}
	return ""
}

// coerceEnvValue parses a raw env value into the target's Go kind. A list
// (reflect.Slice) splits on commas and coerces each element, matching the way
// a default tag parses so the two agree: a variable that overrides a list
// default has the same shape as the default itself. A map, struct or other
// non-scalar is refused: the env layer is a flat per-key interface and a
// variable that would have to parse structured JSON belongs in the file
// layer or the DB.
//
// Every error message names ONLY the expected kind, never the input value:
// an env value may be a bare secret name, a URL, or any other string an
// operator would rather not see echoed back in a log line. The caller
// (LoadEnv) composes this message with the variable's name.
func coerceEnvValue(s string, t reflect.Type) (any, error) {
	if !envSettable(t) {
		return nil, fmt.Errorf("%s is not a scalar or list; set it in the file layer or the platform binding", t)
	}
	switch t.Kind() {
	case reflect.Slice:
		v, err := listDefault(s, t)
		if err != nil {
			return nil, fmt.Errorf("expected a comma-separated list of %s", t.Elem().Kind())
		}
		return v, nil
	}
	v, err := coerceDefault(s, t.Kind())
	if err != nil {
		article := "a"
		if strings.ContainsRune("aeiou", rune(t.Kind().String()[0])) {
			article = "an"
		}
		return nil, fmt.Errorf("expected %s %s", article, t.Kind())
	}
	return v, nil
}

// envSettable reports whether the env layer can carry a field of type t: a
// scalar, or a list of scalars. A map, struct, interface or pointer (or a list
// of them) is refused, since a flat per-key variable cannot express it. Both
// coerceEnvValue (what loads) and EnvSettingFacts (what the reference lists)
// go through this one check, so the two cannot drift apart.
func envSettable(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Map, reflect.Struct, reflect.Interface, reflect.Ptr:
		return false
	case reflect.Array:
		return false
	case reflect.Slice:
		return envSettable(t.Elem())
	}
	return true
}
