package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/updatemask"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// CommandType is a registered command in the driver-owned catalog: what a component
// can be told, the "do" half of the telemetry model (the twin of property_type and
// event_type). SettleWindowSeconds is a driver fact (how long the device takes to
// actuate); the target is a two-armed exclusive arc (#590): TargetPropertyType
// names the property a settleable command sets, TargetMetricType the metric ("set
// volume to 50" opens an intended numeric), at most one set and both empty for a
// fire-and-forget command like reboot. ParamsSchema is an optional JSON Schema for
// the invocation params. Official marks a seed-owned, read-only type.
//
// Disruptive marks a command that takes its device down (reboot, #1651): its
// delivery closes the gates of every endpoint of the component on the
// delivering outpost. QuietSeconds is how long the outpost runs nothing against
// them; after it each reopens on its own first up verdict, and HoldSeconds is
// the counted backstop. Neither is the settle window.
//
// PowerOutletParam marks a power command (#1648): it names the param that
// carries the outlet, and the command's hold set is what that outlet feeds
// (its power dependents) rather than the target itself. Empty on every other
// type; set only on a disruptive one.
//
// InstanceParam names the param that carries the instance a command acts on
// (ADR-2877 point 9, the PDU's outlet): an issue records its intended value
// at that instance and settles on that instance's observed series, whichever
// endpoint observes it. Empty on a type that acts on the component's own
// value; when set, one its ParamsSchema declares and requires.
type CommandType struct {
	ID                  string
	Name                string
	Label               string
	Description         string
	ParamsSchema        []byte
	SettleWindowSeconds int
	TargetPropertyType  string
	TargetMetricType    string
	Disruptive          bool
	QuietSeconds        int
	HoldSeconds         int
	PowerOutletParam    string
	InstanceParam       string
	// ValueParam names the param that carries the issue's intended value
	// (set-outlet's state), and IntendedValue is the one value every issue of
	// the type intends (#2891); at most one, each only on a type with a
	// target and held to the target's schema. Neither: the issue's body value.
	ValueParam    string
	IntendedValue json.RawMessage
	// DisruptiveWhen ({"param", "in"}) makes a disruptive type hold only for
	// the issues whose param is one of the values (#2891); nil holds on all.
	DisruptiveWhen json.RawMessage
	// SettleAfterSeconds delays the observation that settles an issue: one
	// counts only once a complete table read confirms the instance at or
	// after issue plus it (#2891), so only on a target read as a table. nil
	// counts any observation after issue. ValueMap maps a value param's
	// value to the value it intends, one it passes through on the way and
	// its own delay ({"reboot": {"intended": "on", "through": "off"}}).
	SettleAfterSeconds *int
	ValueMap           json.RawMessage
	Official           bool
}

// Sentinels for command_type CRUD. Official (seed-owned) command types are read-only.
var (
	ErrCommandTypeNotFound = errors.New("storage: command type not found")
	ErrCommandTypeExists   = errors.New("storage: command type name already exists")
	ErrCommandTypeOfficial = errors.New("storage: official command type is read-only")
	ErrCommandTypeInvalid  = errors.New("storage: command type is invalid")
	// ErrCommandTypeTargetArc names the exclusive arc: the arc CHECK in the
	// schema is the backstop, this sentinel is the message the caller sees.
	ErrCommandTypeTargetArc = errors.New("storage: a command type targets a property or a metric, never both")
)

// commandTypeCols selects a command type with each target arm resolved to a name
// (the both-forms handle), NULL rendered as the empty string.
const commandTypeCols = `id, name, coalesce(label, ''), description, params_schema, settle_window_seconds,
	coalesce((select pt.name from property_type pt where pt.id = command_type.target_property_type_id), '') as target,
	coalesce((select mt.name from metric_type mt where mt.id = command_type.target_metric_type_id), '') as metric_target,
	disruptive, quiet_seconds, hold_seconds, coalesce(power_outlet_param, ''), coalesce(instance_param, ''),
	coalesce(value_param, ''), intended_value, disruptive_when, settle_after_seconds, value_map, official`

func scanCommandType(row pgx.Row) (*CommandType, error) {
	var ct CommandType
	if err := row.Scan(&ct.ID, &ct.Name, &ct.Label, &ct.Description, &ct.ParamsSchema,
		&ct.SettleWindowSeconds, &ct.TargetPropertyType, &ct.TargetMetricType,
		&ct.Disruptive, &ct.QuietSeconds, &ct.HoldSeconds, &ct.PowerOutletParam, &ct.InstanceParam,
		&ct.ValueParam, &ct.IntendedValue, &ct.DisruptiveWhen, &ct.SettleAfterSeconds, &ct.ValueMap, &ct.Official); err != nil {
		return nil, err
	}
	return &ct, nil
}

// UpsertCommandType installs an official command type, authoritative on conflict (the
// boot-seed bucket). Either target arm, when set, resolves by name up front rather
// than with a bare subselect in the insert: a subselect silently NULLs an
// unregistered name, and a seed file must refuse, naming the row, instead of
// quietly dropping its target. Mirrors UpsertEventType otherwise.
func (p *PG) UpsertCommandType(ctx context.Context, ct CommandType) error {
	// The same schema guard as the CRUD lane: the seed must not ship a
	// params_schema an operator would be refused.
	if err := checkSchemaFragment(ct.ParamsSchema, "params_schema"); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w: %w", ct.Name, ErrCommandTypeInvalid, err)
	}
	// Named like the target refusals beside it: a seed defect has to say which
	// row it is in, since the seed run is what a boot fails on.
	if err := checkSettleWindow(ct.SettleWindowSeconds); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	if err := checkDisruption(ct.Disruptive, ct.QuietSeconds, ct.HoldSeconds); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	if err := checkPowerOutletParam(ct.Disruptive, ct.PowerOutletParam); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	if err := checkInstanceParam(ct.ParamsSchema, ct.InstanceParam); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	if err := checkDisruptiveWhen(ct.ParamsSchema, ct.Disruptive, ct.DisruptiveWhen); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	// A shipped command type targets a shipped key (#1432).
	ns := ""
	if ct.Official {
		ns = NamespaceBuiltin
	}
	propID, metricID, err := resolveTargets(ctx, p.pool, ct.TargetPropertyType, ct.TargetMetricType, ns)
	if err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	if err := checkCommandValue(ctx, p.pool, commandValueRow{Schema: ct.ParamsSchema, ValueParam: ct.ValueParam, InstanceParam: ct.InstanceParam,
		Intended: ct.IntendedValue, ValueMap: ct.ValueMap, SettleAfter: ct.SettleAfterSeconds, Window: ct.SettleWindowSeconds,
		PropID: propID, MetricID: metricID, TargetName: ct.TargetPropertyType + ct.TargetMetricType}, !ct.Official); err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	_, err = p.pool.Exec(ctx, `
		insert into command_type (namespace, name, label, description, params_schema, settle_window_seconds, target_property_type_id, target_metric_type_id, official,
			disruptive, quiet_seconds, hold_seconds, power_outlet_param, instance_param, value_param, intended_value, disruptive_when,
			settle_after_seconds, value_map)
		values (case when $8 then 'builtin' else 'local' end, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, nullif($12, ''), nullif($13, ''),
			nullif($14, ''), $15::jsonb, $16::jsonb, $17, $18::jsonb)
		on conflict (namespace, name) do update set
			label = excluded.label, description = excluded.description,
			params_schema = excluded.params_schema, settle_window_seconds = excluded.settle_window_seconds,
			target_property_type_id = excluded.target_property_type_id,
			target_metric_type_id = excluded.target_metric_type_id, official = excluded.official,
			disruptive = excluded.disruptive, quiet_seconds = excluded.quiet_seconds, hold_seconds = excluded.hold_seconds,
			power_outlet_param = excluded.power_outlet_param, instance_param = excluded.instance_param,
			value_param = excluded.value_param, intended_value = excluded.intended_value, disruptive_when = excluded.disruptive_when,
			settle_after_seconds = excluded.settle_after_seconds, value_map = excluded.value_map`,
		ct.Name, labelOrNull(ct.Label), ct.Description, schemaArg(ct.ParamsSchema), ct.SettleWindowSeconds, propID, metricID, ct.Official,
		ct.Disruptive, ct.QuietSeconds, ct.HoldSeconds, ct.PowerOutletParam, ct.InstanceParam, ct.ValueParam, schemaArg(ct.IntendedValue), schemaArg(ct.DisruptiveWhen),
		ct.SettleAfterSeconds, schemaArg(ct.ValueMap))
	if err != nil {
		return fmt.Errorf("storage: upsert command type %q: %w", ct.Name, err)
	}
	return nil
}

// ListCommandTypes returns every registered command type. Fleet-wide reference data.
func (p *PG) ListCommandTypes(ctx context.Context) ([]CommandType, error) {
	rows, err := p.pool.Query(ctx, `select `+commandTypeCols+` from command_type`)
	if err != nil {
		return nil, fmt.Errorf("storage: list command types: %w", err)
	}
	defer rows.Close()
	var out []CommandType
	for rows.Next() {
		ct, err := scanCommandType(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan command type: %w", err)
		}
		out = append(out, *ct)
	}
	return out, rows.Err()
}

// GetCommandType resolves one command type by name.
func (p *PG) GetCommandType(ctx context.Context, name string) (*CommandType, error) {
	if err := RejectAddressForm("command_type", name); err != nil {
		return nil, err
	}
	ct, err := scanCommandType(p.pool.QueryRow(ctx, `select `+commandTypeCols+` from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCommandTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get command type %q: %w", name, err)
	}
	return ct, nil
}

// CommandTypeSpec is the create input for a custom command type. The target is a
// two-armed exclusive arc: at most one of TargetPropertyType and TargetMetricType.
type CommandTypeSpec struct {
	Name                string
	Label               string
	Description         string
	ParamsSchema        []byte
	SettleWindowSeconds int
	TargetPropertyType  string
	TargetMetricType    string
	Disruptive          bool
	QuietSeconds        int
	HoldSeconds         int
	PowerOutletParam    string
	InstanceParam       string
	ValueParam          string
	IntendedValue       json.RawMessage
	DisruptiveWhen      json.RawMessage
	SettleAfterSeconds  *int
	ValueMap            json.RawMessage
}

// The command_type fields a PATCH can write, spelled as the wire body spells
// them, because an update_mask names wire fields (ADR-0091).
const (
	CommandTypeFieldLabel               = "label"
	CommandTypeFieldDescription         = "description"
	CommandTypeFieldParamsSchema        = "params_schema"
	CommandTypeFieldSettleWindowSeconds = "settle_window_seconds"
	CommandTypeFieldTargetPropertyType  = "target_property_type"
	CommandTypeFieldTargetMetricType    = "target_metric_type"
	CommandTypeFieldDisruptive          = "disruptive"
	CommandTypeFieldQuietSeconds        = "quiet_seconds"
	CommandTypeFieldHoldSeconds         = "hold_seconds"
	CommandTypeFieldPowerOutletParam    = "power_outlet_param"
	CommandTypeFieldInstanceParam       = "instance_param"
	CommandTypeFieldValueParam          = "value_param"
	CommandTypeFieldIntendedValue       = "intended_value"
	CommandTypeFieldDisruptiveWhen      = "disruptive_when"
	CommandTypeFieldSettleAfterSeconds  = "settle_after_seconds"
	CommandTypeFieldValueMap            = "value_map"
)

// CommandTypePatchFields is every field a command_type PATCH lets a write set,
// in the order a refusal lists them.
var CommandTypePatchFields = []string{
	CommandTypeFieldLabel, CommandTypeFieldDescription, CommandTypeFieldParamsSchema,
	CommandTypeFieldSettleWindowSeconds, CommandTypeFieldTargetPropertyType, CommandTypeFieldTargetMetricType,
	CommandTypeFieldDisruptive, CommandTypeFieldQuietSeconds, CommandTypeFieldHoldSeconds,
	CommandTypeFieldPowerOutletParam, CommandTypeFieldInstanceParam,
	CommandTypeFieldValueParam, CommandTypeFieldIntendedValue, CommandTypeFieldDisruptiveWhen,
	CommandTypeFieldSettleAfterSeconds, CommandTypeFieldValueMap,
}

// CommandTypePatch carries the mutable fields; a nil field is unchanged. The name is
// fixed at create. The target is one fact with two forms: setting either arm
// non-empty replaces it wholesale (the other arm clears), the empty string clears
// the named arm, and naming both arms non-empty is the arc refusal.
//
// ParamsSchema is a nullable object with no empty value to overload, so it
// clears by being named in Write with no bytes (#1189, ADR-0106's rule).
type CommandTypePatch struct {
	Label               *string
	Description         *string
	ParamsSchema        []byte
	SettleWindowSeconds *int
	TargetPropertyType  *string
	TargetMetricType    *string
	Disruptive          *bool
	QuietSeconds        *int
	HoldSeconds         *int
	// PowerOutletParam: the empty string clears it.
	PowerOutletParam *string
	// InstanceParam: the empty string clears it.
	InstanceParam *string
	// ValueParam: the empty string clears it.
	ValueParam *string
	// IntendedValue is a JSON value with no empty form, so like ParamsSchema
	// it clears by being named in Write with no bytes.
	IntendedValue json.RawMessage
	// DisruptiveWhen and ValueMap clear the same way.
	DisruptiveWhen json.RawMessage
	ValueMap       json.RawMessage
	// SettleAfterSeconds clears by being named in Write with no value.
	SettleAfterSeconds *int
	// Write is the resolved update_mask: the fields this write writes. NIL means
	// the caller sent no mask, read as the implied mask of the fields the patch
	// populated. A NON-NIL empty set names no fields and writes nothing.
	Write updatemask.Fields
}

// Populated is the patch's implied mask: the fields it carries a value for.
// Exported because the API resolves the wire mask against the same patch it is
// about to write, so "populated" is defined once for both layers.
func (p CommandTypePatch) Populated() updatemask.Fields {
	f := updatemask.Fields{}
	populatedIf(f, CommandTypeFieldLabel, p.Label != nil)
	populatedIf(f, CommandTypeFieldDescription, p.Description != nil)
	populatedIf(f, CommandTypeFieldParamsSchema, len(p.ParamsSchema) > 0)
	populatedIf(f, CommandTypeFieldSettleWindowSeconds, p.SettleWindowSeconds != nil)
	populatedIf(f, CommandTypeFieldTargetPropertyType, p.TargetPropertyType != nil)
	populatedIf(f, CommandTypeFieldTargetMetricType, p.TargetMetricType != nil)
	populatedIf(f, CommandTypeFieldDisruptive, p.Disruptive != nil)
	populatedIf(f, CommandTypeFieldQuietSeconds, p.QuietSeconds != nil)
	populatedIf(f, CommandTypeFieldHoldSeconds, p.HoldSeconds != nil)
	populatedIf(f, CommandTypeFieldPowerOutletParam, p.PowerOutletParam != nil)
	populatedIf(f, CommandTypeFieldInstanceParam, p.InstanceParam != nil)
	populatedIf(f, CommandTypeFieldValueParam, p.ValueParam != nil)
	populatedIf(f, CommandTypeFieldIntendedValue, len(p.IntendedValue) > 0)
	populatedIf(f, CommandTypeFieldDisruptiveWhen, len(p.DisruptiveWhen) > 0)
	populatedIf(f, CommandTypeFieldValueMap, len(p.ValueMap) > 0)
	populatedIf(f, CommandTypeFieldSettleAfterSeconds, p.SettleAfterSeconds != nil)
	return f
}

func (p CommandTypePatch) writeFields() updatemask.Fields {
	if p.Write != nil {
		return p.Write
	}
	return updatemask.Implied(p.Populated())
}

// masked is the patch this write actually stores: a field outside the write set
// is nil (unchanged), and a field named with no value is its zero value (the
// clear, or the empty string a NOT NULL column reads as one). ParamsSchema is not
// folded in here, because its clear is the write set itself, read by the SQL.
func (p CommandTypePatch) masked() CommandTypePatch {
	w := p.writeFields()
	return CommandTypePatch{
		Label:               maskedPtr(w, CommandTypeFieldLabel, p.Label),
		Description:         maskedPtr(w, CommandTypeFieldDescription, p.Description),
		ParamsSchema:        p.ParamsSchema,
		SettleWindowSeconds: maskedPtr(w, CommandTypeFieldSettleWindowSeconds, p.SettleWindowSeconds),
		TargetPropertyType:  maskedPtr(w, CommandTypeFieldTargetPropertyType, p.TargetPropertyType),
		TargetMetricType:    maskedPtr(w, CommandTypeFieldTargetMetricType, p.TargetMetricType),
		Disruptive:          maskedPtr(w, CommandTypeFieldDisruptive, p.Disruptive),
		QuietSeconds:        maskedPtr(w, CommandTypeFieldQuietSeconds, p.QuietSeconds),
		HoldSeconds:         maskedPtr(w, CommandTypeFieldHoldSeconds, p.HoldSeconds),
		PowerOutletParam:    maskedPtr(w, CommandTypeFieldPowerOutletParam, p.PowerOutletParam),
		InstanceParam:       maskedPtr(w, CommandTypeFieldInstanceParam, p.InstanceParam),
		ValueParam:          maskedPtr(w, CommandTypeFieldValueParam, p.ValueParam),
		IntendedValue:       p.IntendedValue,
		DisruptiveWhen:      p.DisruptiveWhen,
		ValueMap:            p.ValueMap,
		SettleAfterSeconds:  p.SettleAfterSeconds,
		Write:               w,
	}
}

func guardCommandTypeMutable(ctx context.Context, q querier, name string) error {
	if err := RejectAddressForm("command_type", name); err != nil {
		return err
	}
	var official bool
	err := q.QueryRow(ctx, `select official from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1`, name).Scan(&official)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCommandTypeNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: load command type %q: %w", name, err)
	}
	if official {
		return ErrCommandTypeOfficial
	}
	return nil
}

// checkSettleWindow refuses a negative settle window (#718).
//
// The window is a DURATION the driver states, so the domain has a floor at zero
// and nothing below it means anything. What makes a negative one worth a
// refusal rather than a shrug is that it is INVISIBLE: [Settle] tests
// `windowSeconds > 0`, so -5 behaves exactly as 0 does, terminal by
// construction with no waiting at all. An operator who typed one would see the
// number they typed on the row and get behaviour that has nothing to do with
// it, on every command of that type, with nothing anywhere saying so.
//
// Zero is deliberately not refused. It is the documented way to say "settle
// immediately", a claim about intent that ADR-0108 made terminal before any
// arithmetic runs, and the shipped `reboot` type carries it. Refusing zero
// beside a target arm was considered under #718 and is not taken here: see the
// issue for why that is an architect's call rather than this guard's, since it
// would reverse ADR-0108's stated consequence for an operator's own zero-window
// type. This floor is the smallest one that admits every meaning the field has.
func checkSettleWindow(seconds int) error {
	if seconds < 0 {
		return fmt.Errorf("%w: settle_window_seconds is a duration and cannot be negative (got %d); 0 means settle immediately", ErrCommandTypeInvalid, seconds)
	}
	return nil
}

// checkDisruption refuses the disruption shapes that mean nothing (#1651): a
// negative duration; a quiet or a hold on a type that disrupts nothing, since
// no gate would ever close for it to time; and a hold that does not outlast
// the quiet, since the backstop would fire before any up verdict could be
// read. The schema's CHECK is the backstop, this is the message.
func checkDisruption(disruptive bool, quiet, hold int) error {
	switch {
	case quiet < 0:
		return fmt.Errorf("%w: quiet_seconds is a duration and cannot be negative (got %d)", ErrCommandTypeInvalid, quiet)
	case hold < 0:
		return fmt.Errorf("%w: hold_seconds is a duration and cannot be negative (got %d)", ErrCommandTypeInvalid, hold)
	case !disruptive && quiet != 0:
		return fmt.Errorf("%w: quiet_seconds is only for a disruptive type (got %d on one that is not)", ErrCommandTypeInvalid, quiet)
	case !disruptive && hold != 0:
		return fmt.Errorf("%w: hold_seconds is only for a disruptive type (got %d on one that is not)", ErrCommandTypeInvalid, hold)
	case disruptive && hold <= quiet:
		return fmt.Errorf("%w: hold_seconds (%d) must be greater than quiet_seconds (%d): the backstop has to outlast the quiet", ErrCommandTypeInvalid, hold, quiet)
	}
	return nil
}

// checkPowerOutletParam refuses a power-command marker on a type that
// disrupts nothing (#1648): a power command takes down what its outlet feeds,
// so a non-disruptive one would name an outlet no gate ever closes for. A
// param name is a key, so it is bounded like one. The schema's CHECK is the
// backstop, this is the message.
func checkPowerOutletParam(disruptive bool, param string) error {
	switch {
	case param == "":
		return nil
	case !disruptive:
		return fmt.Errorf("%w: power_outlet_param is only for a disruptive type (got %q on one that is not)", ErrCommandTypeInvalid, param)
	case len(param) > 64:
		return fmt.Errorf("%w: power_outlet_param is a param name of at most 64 characters", ErrCommandTypeInvalid)
	}
	return nil
}

// resolveTarget checks a target name exists in the named classifier catalog and
// is a key a command may write, and returns its id, or an invalid error naming
// the target. An empty name is a nil id (no target on that arm). The catalog is
// a compile-time constant at every call site ("property_type" or
// "metric_type"), never caller input.
//
// A command opens an intended value on its target and its reply lands as an
// observation of it, so the target's writer class must admit a command
// (ADR-0161): a native probe key is the outpost's observation, health the
// rollup's, a calc rule's output that rule's. The create, the retarget and the
// seed all resolve here, and the issue holds the stored target to the same
// check, so a command type stored before this refusal opens nothing either.
func resolveTarget(ctx context.Context, q querier, catalog, name, namespace string) (*string, error) {
	if name == "" {
		return nil, nil
	}
	noun := strings.TrimSuffix(catalog, "_type")
	var id string
	err := q.QueryRow(ctx, `select t.id from `+catalogRows(catalog, namespace)+` t where t.name = $1`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: target %s %q is not registered", ErrCommandTypeInvalid, noun, name)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: resolve target %s %q: %w", noun, name, err)
	}
	lane := writeProperty
	if catalog == "metric_type" {
		lane = writeMetric
	}
	if err := admitWrites(ctx, q, lane, gatewayWriter(writerclass.Command), []keyedWrite{{key: name}}); err != nil {
		return nil, fmt.Errorf("%w: target %s %q: %w", ErrCommandTypeInvalid, noun, name, err)
	}
	return &id, nil
}

// resolveTargets resolves both target arms at once, refusing when both are set:
// the exclusive arc surfaces here as a named refusal, with the schema's CHECK as
// the backstop rather than the message.
func resolveTargets(ctx context.Context, q querier, propertyName, metricName, namespace string) (propID, metricID *string, err error) {
	if propertyName != "" && metricName != "" {
		return nil, nil, ErrCommandTypeTargetArc
	}
	if propID, err = resolveTarget(ctx, q, "property_type", propertyName, namespace); err != nil {
		return nil, nil, err
	}
	if metricID, err = resolveTarget(ctx, q, "metric_type", metricName, namespace); err != nil {
		return nil, nil, err
	}
	return propID, metricID, nil
}

// CreateEventType-style create: a custom (official=false) command type, audited. The
// name must be a valid key, the params_schema well-formed JSON, and the target (when
// set) a registered property or metric type, at most one arm of the exclusive arc.
// A duplicate name is ErrCommandTypeExists.
func (p *PG) CreateCommandType(ctx context.Context, actorID string, spec CommandTypeSpec) (*CommandType, error) {
	if err := ValidateName("command_type", spec.Name); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommandTypeInvalid, err)
	}
	if err := checkSchemaFragment(spec.ParamsSchema, "params_schema"); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommandTypeInvalid, err)
	}
	if err := checkSettleWindow(spec.SettleWindowSeconds); err != nil {
		return nil, err
	}
	if err := checkDisruption(spec.Disruptive, spec.QuietSeconds, spec.HoldSeconds); err != nil {
		return nil, err
	}
	if err := checkPowerOutletParam(spec.Disruptive, spec.PowerOutletParam); err != nil {
		return nil, err
	}
	if err := checkInstanceParam(spec.ParamsSchema, spec.InstanceParam); err != nil {
		return nil, err
	}
	if err := checkDisruptiveWhen(spec.ParamsSchema, spec.Disruptive, spec.DisruptiveWhen); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create command type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	propTarget, metricTarget, err := resolveTargets(ctx, tx, spec.TargetPropertyType, spec.TargetMetricType, "")
	if err != nil {
		return nil, err
	}
	if err := checkCommandValue(ctx, tx, commandValueRow{Schema: spec.ParamsSchema, ValueParam: spec.ValueParam, InstanceParam: spec.InstanceParam,
		Intended: spec.IntendedValue, ValueMap: spec.ValueMap, SettleAfter: spec.SettleAfterSeconds, Window: spec.SettleWindowSeconds,
		PropID: propTarget, MetricID: metricTarget, TargetName: spec.TargetPropertyType + spec.TargetMetricType}, true); err != nil {
		return nil, err
	}
	// The insert returns the generated id so the audit row can key on the primary
	// key, which survives a later rename, rather than on the name.
	var ctID string
	if err := tx.QueryRow(ctx,
		`insert into command_type (name, label, description, params_schema, settle_window_seconds, target_property_type_id, target_metric_type_id, official,
			disruptive, quiet_seconds, hold_seconds, power_outlet_param, instance_param, value_param, intended_value, disruptive_when,
			settle_after_seconds, value_map)
		 values ($1, $2, $3, $4, $5, $6, $7, false, $8, $9, $10, nullif($11, ''), nullif($12, ''), nullif($13, ''), $14::jsonb, $15::jsonb,
			$16, $17::jsonb)
		 returning id`,
		spec.Name, labelOrNull(spec.Label), spec.Description, schemaArg(spec.ParamsSchema), spec.SettleWindowSeconds, propTarget, metricTarget,
		spec.Disruptive, spec.QuietSeconds, spec.HoldSeconds, spec.PowerOutletParam, spec.InstanceParam,
		spec.ValueParam, schemaArg(spec.IntendedValue), schemaArg(spec.DisruptiveWhen),
		spec.SettleAfterSeconds, schemaArg(spec.ValueMap)).Scan(&ctID); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrCommandTypeExists
		}
		return nil, fmt.Errorf("storage: insert command type %q: %w", spec.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "command_type", ctID, nil, spec); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create command type: %w", err)
	}
	return p.GetCommandType(ctx, spec.Name)
}

// UpdateCommandType patches a custom command type's mutable fields (nil unchanged).
func (p *PG) UpdateCommandType(ctx context.Context, actorID, name string, patch CommandTypePatch) (*CommandType, error) {
	patch = patch.masked()
	if err := checkSchemaFragment(patch.ParamsSchema, "params_schema"); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCommandTypeInvalid, err)
	}
	if patch.SettleWindowSeconds != nil {
		if err := checkSettleWindow(*patch.SettleWindowSeconds); err != nil {
			return nil, err
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update command type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardCommandTypeMutable(ctx, tx, name); err != nil {
		return nil, err
	}
	before, err := catalogAuditImage(ctx, tx, "command_type", name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCommandTypeNotFound
		}
		return nil, fmt.Errorf("storage: audit image command_type %q: %w", name, err)
	}
	// The disruption check spans four columns, so it reads the merged row: a
	// patch of one is refused by what the others already hold.
	if patch.Disruptive != nil || patch.QuietSeconds != nil || patch.HoldSeconds != nil || patch.PowerOutletParam != nil {
		var disruptive bool
		var quiet, hold int
		var powerParam string
		if err := tx.QueryRow(ctx, `select disruptive, quiet_seconds, hold_seconds, coalesce(power_outlet_param, '') from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1`, name).
			Scan(&disruptive, &quiet, &hold, &powerParam); err != nil {
			return nil, fmt.Errorf("storage: load command type %q: %w", name, err)
		}
		if patch.Disruptive != nil {
			disruptive = *patch.Disruptive
		}
		if patch.QuietSeconds != nil {
			quiet = *patch.QuietSeconds
		}
		if patch.HoldSeconds != nil {
			hold = *patch.HoldSeconds
		}
		if patch.PowerOutletParam != nil {
			powerParam = *patch.PowerOutletParam
		}
		if err := checkDisruption(disruptive, quiet, hold); err != nil {
			return nil, err
		}
		if err := checkPowerOutletParam(disruptive, powerParam); err != nil {
			return nil, err
		}
	}
	// The instance param is held to the params_schema beside it, so it too
	// reads the merged row: a schema patch that drops the param is refused as
	// a param patch naming one the schema lacks is. The row is taken FOR
	// UPDATE, so a concurrent patch of the other half waits and is checked
	// against this one's result rather than both passing on what each read.
	if patch.InstanceParam != nil || patch.Write.Has(CommandTypeFieldParamsSchema) {
		var schema []byte
		var param string
		if err := tx.QueryRow(ctx, `select params_schema, coalesce(instance_param, '') from command_type
			where id = (select id from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1) for update`, name).
			Scan(&schema, &param); err != nil {
			return nil, fmt.Errorf("storage: load command type %q: %w", name, err)
		}
		if patch.Write.Has(CommandTypeFieldParamsSchema) {
			schema = patch.ParamsSchema
		}
		if patch.InstanceParam != nil {
			param = *patch.InstanceParam
		}
		if err := checkInstanceParam(schema, param); err != nil {
			return nil, err
		}
	}
	// Each arm is resolved and replaced only when the patch sets it. Naming both
	// arms non-empty in one patch is the arc refusal, before any SQL runs.
	if patch.TargetPropertyType != nil && patch.TargetMetricType != nil &&
		*patch.TargetPropertyType != "" && *patch.TargetMetricType != "" {
		return nil, ErrCommandTypeTargetArc
	}
	var propTarget, metricTarget *string
	if patch.TargetPropertyType != nil {
		propTarget, err = resolveTarget(ctx, tx, "property_type", *patch.TargetPropertyType, "")
		if err != nil {
			return nil, err
		}
	}
	if patch.TargetMetricType != nil {
		metricTarget, err = resolveTarget(ctx, tx, "metric_type", *patch.TargetMetricType, "")
		if err != nil {
			return nil, err
		}
	}
	// The target is one fact with two forms: writing a non-empty arm clears the
	// other, so the arc CHECK can never trip on a patch that names one target.
	setLabel, labelVal := labelPatch(patch.Label)
	if _, err := tx.Exec(ctx, `
		update command_type set
			label          = case when $10::boolean then $2 else label end,
			description           = coalesce($3, description),
			params_schema         = case when $15::boolean then $4::jsonb else params_schema end,
			settle_window_seconds = coalesce($5, settle_window_seconds),
			target_property_type_id = case
				when $6::boolean then $7::uuid
				when $8::boolean and $9::uuid is not null then null
				else target_property_type_id end,
			target_metric_type_id = case
				when $8::boolean then $9::uuid
				when $6::boolean and $7::uuid is not null then null
				else target_metric_type_id end,
			disruptive    = coalesce($11, disruptive),
			quiet_seconds = coalesce($12, quiet_seconds),
			hold_seconds  = coalesce($13, hold_seconds),
			power_outlet_param = case when $14::text is null then power_outlet_param else nullif($14, '') end,
			instance_param = case when $16::text is null then instance_param else nullif($16, '') end,
			value_param = case when $17::text is null then value_param else nullif($17, '') end,
			intended_value = case when $18::boolean then $19::jsonb else intended_value end,
			disruptive_when = case when $20::boolean then $21::jsonb else disruptive_when end,
			value_map = case when $22::boolean then $23::jsonb else value_map end,
			settle_after_seconds = case when $24::boolean then $25::integer else settle_after_seconds end
		where id = (select id from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1)`,
		name, labelVal, patch.Description, schemaArg(patch.ParamsSchema), patch.SettleWindowSeconds,
		patch.TargetPropertyType != nil, propTarget, patch.TargetMetricType != nil, metricTarget, setLabel,
		patch.Disruptive, patch.QuietSeconds, patch.HoldSeconds, patch.PowerOutletParam,
		patch.Write.Has(CommandTypeFieldParamsSchema), patch.InstanceParam,
		patch.ValueParam, patch.Write.Has(CommandTypeFieldIntendedValue), schemaArg(patch.IntendedValue),
		patch.Write.Has(CommandTypeFieldDisruptiveWhen), schemaArg(patch.DisruptiveWhen),
		patch.Write.Has(CommandTypeFieldValueMap), schemaArg(patch.ValueMap),
		patch.Write.Has(CommandTypeFieldSettleAfterSeconds), patch.SettleAfterSeconds); err != nil {
		if isValueSourceViolation(err) {
			return nil, fmt.Errorf("%w: intended_value and value_param are exclusive: the merged row would carry both", ErrCommandTypeInvalid)
		}
		if isSettleGateViolation(err) {
			return nil, fmt.Errorf("%w: the merged row's settle_after_seconds or value_map does not fit it (a delay below the window, a value map beside a value_param)", ErrCommandTypeInvalid)
		}
		if isDisruptiveWhenViolation(err) {
			return nil, fmt.Errorf("%w: disruptive_when is only for a disruptive type: the merged row would carry one on a type that is not", ErrCommandTypeInvalid)
		}
		return nil, fmt.Errorf("storage: update command type %q: %w", name, err)
	}
	// The value source is held to the merged row: a patch of the schema, the
	// target, the instance param or either source half is checked against
	// what the row now holds, the row locked by this update.
	if err := checkStoredCommandValue(ctx, tx, name); err != nil {
		return nil, err
	}
	ct, err := scanCommandType(tx.QueryRow(ctx, `select `+commandTypeCols+` from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1`, name))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCommandTypeNotFound
		}
		return nil, fmt.Errorf("storage: reload command type %q: %w", name, err)
	}
	after, err := catalogAuditImage(ctx, tx, "command_type", name)
	if err != nil {
		return nil, fmt.Errorf("storage: audit image command_type %q: %w", name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "command_type", ct.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update command type: %w", err)
	}
	return ct, nil
}

// DeleteCommandType removes a custom command type. Official types are read-only.
func (p *PG) DeleteCommandType(ctx context.Context, actorID, name string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete command type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := guardCommandTypeMutable(ctx, tx, name); err != nil {
		return err
	}
	before, err := catalogAuditImage(ctx, tx, "command_type", name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCommandTypeNotFound
		}
		return fmt.Errorf("storage: audit image command_type %q: %w", name, err)
	}
	if _, err := tx.Exec(ctx, `delete from command_type where id = (select id from `+refRows("command_type", name)+` command_type where `+catalogRefCol(name)+` = $1)`, name); err != nil {
		return fmt.Errorf("storage: delete command type %q: %w", name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "command_type", auditImageID(before), before, nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete command type: %w", err)
	}
	return nil
}
