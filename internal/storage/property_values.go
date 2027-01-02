package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
	"github.com/hyperscaleav/omniglass/internal/writerclass"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Property is one declared-value series row (#591): a declared value is a row
// in the property series like any other, distinguished by provenance='declared',
// and its current value is the latest row per (type, owner arc, instance,
// provenance). It carries the same owner exclusive-arc as metric and event:
// OwnerKind picks the arc, OwnerID is the fleet address (the owner's name).
type Property struct {
	ID               string
	OwnerKind        string
	OwnerID          string
	PropertyTypeName string
	PropertyTypeID   string
	Instance         string
	Provenance       string
	Value            json.RawMessage
	TS               time.Time
}

// EffectiveProperty is one property an owner has: the set value when present,
// otherwise a calc rule's value, otherwise what was last observed (on a
// contract property), otherwise the contract default (Value = coalesce(set,
// calculated, observed, default), IsSet marking the override), or no value
// at all for a key the owner only observes or was told (#1297), whose standing
// is its Reconciliation. FromContract distinguishes a property the
// component's product declares from an ad-hoc one set directly on the component
// (including every property on a productless component), so the surface can show
// the contract and the off-contract additions differently.
type EffectiveProperty struct {
	PropertyTypeName string
	PropertyTypeID   string
	Label            string // optional human label; empty when unset
	DataType         string
	Required         bool // from the product contract; always false for an ad-hoc property
	DefaultValue     json.RawMessage
	SetValue         json.RawMessage // nil when the component has not set it
	Value            json.RawMessage // coalesce(SetValue, calculated, observed, DefaultValue)
	IsSet            bool
	FromContract     bool
	ValueID          string // the property id when set; empty when unset (what the surface clears)
	// SourceRule and SourceRuleID name the calc rule whose calculated sample
	// is the value (its name when written, and its id), "" for any other
	// (#999, #1018): a property a calc rule writes resolves to its latest
	// calculated sample where nothing declares a value.
	SourceRule   string
	SourceRuleID string
	// Calc is when the rule last worked the value out and what is wrong with it
	// (#4268); the zero standing for a value no calc rule gives.
	Calc CalcStanding
	// Reconciliation is the row's want/told/is pivot (#1297), nil on a row a
	// calc rule writes that nothing declares: a calculated value is not what
	// anyone asked for, so there is nothing to reconcile it against.
	Reconciliation *PropertyReconciliation
	// ValueOrigin is where the row's standing value came from (#2864): an
	// operator's declaration, the calc rule that derived it, the observer's
	// driver poll or listener and managing component (a contract property that
	// was observed), or the contract default; the zero Origin when nothing
	// gives it a value.
	ValueOrigin valueorigin.Origin
	// ObservedAt is when the observed value (Reconciliation.Is) was last
	// observed (#3091): the latest batch that delivered it, changed or not,
	// whatever observer delivered it (a poll, a probe, a listener, a push).
	// Nil when the property is not observed and before a batch stamps it.
	ObservedAt *time.Time
	// Identity is the key's place among what identifies a component (#4039),
	// by its own drivers and those of the components that report on it.
	Identity valueorigin.IdentityPlace
}

// Property-value sentinels. Clearing a value the owner never set is the explicit
// ErrPropertyNotFound; a write naming an owner or property that does not exist
// trips the arc or property FK and surfaces as ErrPropertyRefNotFound (a request
// fault the API reports as 422, not a server error).
var (
	ErrPropertyNotFound    = errors.New("storage: property value not found")
	ErrPropertyRefNotFound = errors.New("storage: property value references a missing owner or property")
)

// declaredProvenance is the provenance of an operator assertion, the only one
// the declared-value writes below produce.
const declaredProvenance = "declared"

// declaredCurrentExpr resolves a declared series row to its current jsonb
// value: the value column carries the exact jsonb (bool and json round-trip),
// and a JSON null is the unset tombstone, resolving to SQL NULL (no value).
const declaredCurrentExpr = `nullif(value, 'null'::jsonb)`

// observedValueExpr reads an observed row's stored value as the typed jsonb a
// declared or intended row of the same property holds (#1202). An observed
// value is stored as the JSON string of its text form (the ingest's
// propertyText, over to_jsonb(text)), a declared one as typed jsonb, so a
// bool observed true is "true" beside a declared true, and a json value is
// its compact text. This is the one place the two encodings are reconciled:
// every read that sets an observed value beside a declared or intended one
// goes through it, and sameValue compares the results. value is the column
// expression (the stored jsonb), dataType a SQL expression for the property
// type's data_type. A string property is read as stored (its text is its
// value); a json property whose text is not JSON is a JSON string and stays
// one. The JSON null literal is no value, as declaredCurrentExpr has it.
func observedValueExpr(value, dataType string) string {
	return fmt.Sprintf(`case
		when jsonb_typeof(%[1]s) <> 'string' then nullif(%[1]s, 'null'::jsonb)
		when %[2]s = 'bool' and %[1]s #>> '{}' in ('true', 'false') then to_jsonb((%[1]s #>> '{}')::boolean)
		when %[2]s = 'json' and %[1]s #>> '{}' <> 'null' and (%[1]s #>> '{}') is json value then (%[1]s #>> '{}')::jsonb
		else %[1]s end`, value, dataType)
}

// keyDataTypeSQL is the data_type of the property type a read names by $3, the
// argument observedValueExpr takes.
const keyDataTypeSQL = `(select k.data_type from property_type_in_effect() k where k.name = $3)`

// observedPropertySQL is latestObservedPerInstanceSQL over the property lane,
// each instance's value read typed (observedValueExpr).
func observedPropertySQL(col string) string {
	return latestObservedPerInstanceSQL("property", observedValueExpr("value", keyDataTypeSQL), col)
}

// declaredSeriesCols is the read shape of one declared series row.
const declaredSeriesCols = `id::text, owner_kind, (select pr.name from property_type pr where pr.id = property.property_type_id) as property_type_name, property.property_type_id as property_type_id, instance, provenance, value, ts`

// scanProperty reads a row into a Property. OwnerID is not in the column
// list (it lives in whichever arc column the owner kind selects), so the caller
// stamps it from the address it queried by.
func scanProperty(row pgx.Row) (*Property, error) {
	var (
		pv    Property
		value []byte
	)
	if err := row.Scan(&pv.ID, &pv.OwnerKind, &pv.PropertyTypeName, &pv.PropertyTypeID, &pv.Instance, &pv.Provenance, &value, &pv.TS); err != nil {
		return nil, err
	}
	pv.Value = copyRaw(value)
	return &pv, nil
}

// SetProperty declares a value for (owner, property, instance) by APPENDING a
// series row, so every edit is history (#591). The save stays idempotent the
// way the observed lane's transition guard is: re-declaring the value already
// current appends nothing and returns the current row. The write and its audit
// are one transaction.
//
// The owner is resolved with the read-then-action split (#736): out of the read
// scope is that kind's non-disclosing not-found, and readable but out of the
// action scope is its forbidden. One resolve, not the two this used to make
// (a single-set owner guard for the check and ownerArcValueInScope for the arc),
// because resolveTargetID returns the id the arc stores.
func (p *PG) SetProperty(ctx context.Context, actorID, ownerKind, ownerID, propertyName, instance string, value json.RawMessage, read, action scope.Set) (*Property, error) {
	_, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	if len(value) == 0 {
		// The tombstone (ClearProperty) is the only no-value declared row; an
		// explicit null set would silently read back as unset.
		return nil, fmt.Errorf("storage: set property value %s/%s: a declared value requires a value", ownerID, propertyName)
	}
	return retryDeadlock(ctx, func() (*Property, error) {
		return p.setPropertyOnce(ctx, actorID, ownerKind, ownerID, propertyName, instance, value, read, action)
	})
}

// setPropertyOnce is one attempt at SetProperty.
func (p *PG) setPropertyOnce(ctx context.Context, actorID, ownerKind, ownerID, propertyName, instance string, value json.RawMessage, read, action scope.Set) (*Property, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin set property value: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	pv, err := p.setPropertyTx(ctx, tx, actorID, ownerKind, ownerID, propertyName, instance, value, read, action)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit set property value: %w", err)
	}
	return pv, nil
}

// setPropertyTx is SetProperty inside the caller's transaction: the one
// declared-value write the property route and a planned create
// (CreatePlan) share.
func (p *PG) setPropertyTx(ctx context.Context, tx pgx.Tx, actorID, ownerKind, ownerID, propertyName, instance string, value json.RawMessage, read, action scope.Set) (*Property, error) {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return nil, err
	}
	// The tombstone (ClearProperty) is the only no-value declared row: an
	// empty value, or a JSON null, would land a row that reads back unset.
	if len(value) == 0 || string(value) == "null" {
		return nil, fmt.Errorf("storage: set property value %s/%s: a declared value requires a value", ownerID, propertyName)
	}
	if err := checkDeclaredValue(ctx, tx, propertyName, value); err != nil {
		return nil, err
	}
	// One scoped resolve, and its result IS the arc value: no second, scope-blind
	// re-resolve of the same reference can follow it (ruling 2, #627), because
	// there is no second resolve at all.
	arc, err := p.resolveTargetID(ctx, tx, ownerKind, ownerID, read, action)
	if err != nil {
		return nil, err
	}
	// An operator's declared value, held to the key's writer class
	// (ADR-0161): never an outpost's observation or the platform's verdict.
	if err := admitWrites(ctx, tx, writeProperty, gatewayWriter(writerclass.Operator), []keyedWrite{{key: propertyName, instance: instance}}); err != nil {
		return nil, err
	}

	// The series' current value is the audit's before-image (ADR-1442); the series
	// lock keeps it the value this append replaces.
	prior, err := p.lockedDeclaredValue(ctx, tx, col, ownerKind, arc, propertyName, instance)
	if err != nil {
		return nil, err
	}

	// cur is the series' current value (its latest row, by insertion: `id desc`,
	// seriesOrderSQL's declared rule, #712); the insert appends only
	// when the declared value actually changes. value is the exact jsonb
	// (ADR-0038's structured value: bool and json round-trip without loss).
	sql := fmt.Sprintf(`
		with cur as (
			select `+declaredCurrentExpr+` as value
			from property
			where owner_kind = $1 and %s = $2
			  and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
			  and instance = $4 and provenance = '`+declaredProvenance+`'
			order by id desc
			limit 1
		)
		insert into property (owner_kind, %s, property_type_id, instance, provenance, value)
		select $1, $2, (select id from property_type_in_effect() property_type where name = $3), $4, '`+declaredProvenance+`', $5::jsonb
		where not exists (select 1 from cur where cur.value = $5::jsonb)
		returning `+declaredSeriesCols, col, col)
	pv, err := scanProperty(tx.QueryRow(ctx, sql, ownerKind, arc, propertyName, instance, []byte(value)))
	if errors.Is(err, pgx.ErrNoRows) {
		// The value already current: nothing appended, nothing to audit. Return
		// the current row so the caller still holds its id.
		pv, err = p.currentDeclared(ctx, tx, col, ownerKind, arc, propertyName, instance)
		if err != nil {
			return nil, err
		}
		pv.OwnerID = ownerID
		return pv, nil
	}
	if err != nil {
		return nil, mapPropertyWriteErr(err)
	}
	pv.OwnerID = ownerID
	if err := writeAuditRes(ctx, tx, actorID, "update", "property", pv.ID,
		auditProperty(ownerKind, ownerID, propertyName, instance, prior),
		auditProperty(ownerKind, ownerID, propertyName, instance, pv.Value)); err != nil {
		return nil, err
	}
	if change, read := handChange(ownerKind, arc, propertyName, instance); read {
		if err := noteHandSet(ctx, tx, arc, pv.PropertyTypeID); err != nil {
			return nil, err
		}
		if err := p.rerunRules(ctx, tx, change); err != nil {
			return nil, err
		}
	}
	return pv, nil
}

// auditProperty is a declared value as its audit image (ADR-1442): the series
// it belongs to and the value it holds, nil (JSON null) for none. The id is the
// audit row's resource_id, and the owner is named by the address the caller
// used, so the row reads the same once the owner is gone.
func auditProperty(ownerKind, ownerID, propertyName, instance string, value json.RawMessage) map[string]any {
	return map[string]any{
		"owner_kind": ownerKind,
		"owner_id":   ownerID,
		"property":   propertyName,
		"instance":   instance,
		"value":      value,
	}
}

// lockedDeclaredValue takes the series' advisory lock (transaction-scoped) and
// reads its current declared value: nil when the series has no row or its
// latest is the unset tombstone. A declared series is append-only, so there is
// no row to `for update`; the lock is what makes the value read here the value
// the caller's append then replaces.
func (p *PG) lockedDeclaredValue(ctx context.Context, tx pgx.Tx, col, ownerKind, arc, propertyName, instance string) (json.RawMessage, error) {
	if err := lockAdvisory(ctx, tx, "declared-property|"+ownerKind+"|"+arc+"|"+propertyName+"|"+instance); err != nil {
		return nil, err
	}
	var value []byte
	err := tx.QueryRow(ctx, fmt.Sprintf(`
		select `+declaredCurrentExpr+`
		from property
		where owner_kind = $1 and %s = $2
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
		  and instance = $4 and provenance = '`+declaredProvenance+`'
		order by id desc
		limit 1`, col), ownerKind, arc, propertyName, instance).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read declared value %s: %w", propertyName, err)
	}
	return copyRaw(value), nil
}

// currentDeclared reads the current declared series row for one series, the
// read half of SetProperty's append-only-on-change guard.
func (p *PG) currentDeclared(ctx context.Context, q querier, col, ownerKind, arc, propertyName, instance string) (*Property, error) {
	sql := fmt.Sprintf(`
		select `+declaredSeriesCols+`
		from property
		where owner_kind = $1 and %s = $2
		  and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
		  and instance = $4 and provenance = '`+declaredProvenance+`'
		order by id desc
		limit 1`, col)
	pv, err := scanProperty(q.QueryRow(ctx, sql, ownerKind, arc, propertyName, instance))
	if err != nil {
		return nil, fmt.Errorf("storage: read current declared value %s: %w", propertyName, err)
	}
	return pv, nil
}

// ClearProperty unsets a declared value by appending a tombstone row (a
// declared row whose value is JSON null), so the unset is itself an edit
// in the series' history and nothing is deleted. Clearing a property with no
// current value (never set, or already tombstoned) stays the explicit
// ErrPropertyNotFound miss. Scope-split and audited like the set (#736).
func (p *PG) ClearProperty(ctx context.Context, actorID, ownerKind, ownerID, propertyName, instance string, read, action scope.Set) error {
	col, err := ownerColumn(ownerKind)
	if err != nil {
		return err
	}
	_, err = retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, p.clearPropertyOnce(ctx, actorID, col, ownerKind, ownerID, propertyName, instance, read, action)
	})
	return err
}

// clearPropertyOnce is one attempt at ClearProperty.
func (p *PG) clearPropertyOnce(ctx context.Context, actorID, col, ownerKind, ownerID, propertyName, instance string, read, action scope.Set) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin clear property value: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// One scoped resolve, and its result IS the arc value: see SetProperty.
	arc, err := p.resolveTargetID(ctx, tx, ownerKind, ownerID, read, action)
	if err != nil {
		return err
	}
	// A tombstone is a declared row too, held to the same writer check.
	if err := admitWrites(ctx, tx, writeProperty, gatewayWriter(writerclass.Operator), []keyedWrite{{key: propertyName, instance: instance}}); err != nil {
		return err
	}

	// What the tombstone unsets is the audit's old image (ADR-1442).
	prior, err := p.lockedDeclaredValue(ctx, tx, col, ownerKind, arc, propertyName, instance)
	if err != nil {
		return err
	}

	// The tombstone appends only when the series has a current value, so an
	// unset-of-unset is a miss rather than a growing pile of tombstones.
	sql := fmt.Sprintf(`
		with cur as (
			select `+declaredCurrentExpr+` as value
			from property
			where owner_kind = $1 and %s = $2
			  and property_type_id = (select id from property_type_in_effect() property_type where name = $3)
			  and instance = $4 and provenance = '`+declaredProvenance+`'
			order by id desc
			limit 1
		)
		insert into property (owner_kind, %s, property_type_id, instance, provenance, value)
		select $1, $2, (select id from property_type_in_effect() property_type where name = $3), $4, '`+declaredProvenance+`', 'null'::jsonb
		from cur
		where cur.value is not null
		returning id::text, property_type_id::text`, col, col)
	var tombstoneID, typeID string
	if err := tx.QueryRow(ctx, sql, ownerKind, arc, propertyName, instance).Scan(&tombstoneID, &typeID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPropertyNotFound
		}
		return fmt.Errorf("storage: clear property value %s/%s: %w", ownerID, propertyName, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "property", tombstoneID,
		auditProperty(ownerKind, ownerID, propertyName, instance, prior), nil); err != nil {
		return err
	}
	change, ruled := handChange(ownerKind, arc, propertyName, instance)
	if ruled {
		if err := noteHandCleared(ctx, tx, ownerKind, arc, typeID); err != nil {
			return err
		}
		if err := p.rerunRules(ctx, tx, change); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit clear property value: %w", err)
	}
	if ruled {
		p.settleHandCleared(ctx, arc, typeID)
	}
	return nil
}

// ownerContract is the only thing that varies between the owner kinds when
// resolving declared properties: where the instance names its classifier, which
// contract table that classifier declares properties in, and which arc column
// carries the instance's own values. The resolution SQL is written once and
// parameterized by this, so component, system, and location resolve through one
// code path (primitive-first) and cannot drift apart.
//
// Every identifier here is a compile-time constant from this table, never caller
// input, so interpolating them into the statement is safe.
type ownerContract struct {
	instanceTable  string // the instance's own table
	classifierCol  string // the instance column naming its classifier ("" = no classifier)
	contractTable  string // where the classifier declares its properties ("" = no contract)
	contractKeyCol string // the contract column matching the classifier
	arcCol         string // the property arc column for this owner kind
	// arcMatch is the instance column the arc points AT: the primary key for the
	// three fleet kinds, and still the name for an outpost until the collection tier
	// converts. Naming it here keeps the query shape identical across kinds.
	arcMatch string
	notFound error
	// metricContractTable is where the classifier declares its metrics, the #587
	// sibling of contractTable keyed by the same contractKeyCol; "" = no metric
	// contract. The metric sample table carries the same arc columns as the
	// property series, so arcCol serves both resolutions.
	metricContractTable string
}

var ownerContracts = map[string]ownerContract{
	"component": {"component", "product_id", "product_property", "product_id", "component_id", "id", ErrComponentNotFound, "product_metric"},
	"system":    {"system", "standard_id", "standard_property", "standard_id", "system_id", "id", ErrSystemNotFound, "standard_metric"},
	"location":  {"location", "location_type", "location_type_property", "location_type_id", "location_id", "id", ErrLocationNotFound, "location_type_metric"},
	// An outpost has the arc but no classifier, so it resolves ad-hoc values only. Its
	// arc points at user_id, the outpost's primary key.
	"outpost": {"outpost", "", "", "", "outpost_id", "user_id", ErrOutpostNotFound, ""},
}

// contractDefaultSQL is a contract line's default as the effective reads take
// it: none on a reserved key (ADR-0161), whose value is its writer's alone, so
// a line stored before contracts refused one lends it nothing. typeAlias is the
// joined type row; $2 binds writerclass.ReservedNames().
func contractDefaultSQL(typeAlias string) string {
	return `case when ` + typeAlias + `.name = any($2::text[]) then null else c.default_value end`
}

// ErrPropertyValueInvalid is a declared value its property type refuses: the
// wrong data type, or a miss of the type's validation (a lifecycle date that is
// not an ISO-8601 calendar date, #2366). A request error (422).
var ErrPropertyValueInvalid = errors.New("storage: property value does not satisfy its property type")

// checkDeclaredValue holds an operator's declared value to its property type's
// data type and validation (key.ValidateValue, the validator every key obeys).
// An unknown property passes here: the insert's foreign key reports it.
func checkDeclaredValue(ctx context.Context, q querier, propertyName string, value json.RawMessage) error {
	var dataType string
	var validation []byte
	err := q.QueryRow(ctx, `select data_type, validation from `+refRows("property_type", propertyName)+` property_type where `+catalogRefCol(propertyName)+` = $1`, propertyName).Scan(&dataType, &validation)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: read property type %s: %w", propertyName, err)
	}
	if err := key.ValidateValue(dataType, value, validation); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrPropertyValueInvalid, propertyName, err)
	}
	return nil
}

// checkContractDefault holds a contract line's default (a product's, a
// standard's or a location type's) to its property type, as checkDeclaredValue
// holds a declared value: every owner under the contract reads the default as
// its own effective value. A line with no default has nothing to check.
func checkContractDefault(ctx context.Context, q querier, propertyName string, def json.RawMessage) error {
	if len(def) == 0 || string(def) == "null" {
		return nil
	}
	return checkDeclaredValue(ctx, q, propertyName, def)
}

// EffectiveProperties is the owner's properties read (#1297): one row per
// property key the owner has, the union of the declared cascade and calc rule
// outputs (declaredProperties) with every key a live observer reports or a
// command set, each row carrying its reconciliation where one applies
// (reconcileProperties). The owner must be within the read scope; an
// out-of-scope owner is its kind's non-disclosing not-found.
func (p *PG) EffectiveProperties(ctx context.Context, ownerKind, ownerID string, read scope.Set) ([]EffectiveProperty, error) {
	oc, ok := ownerContracts[ownerKind]
	if !ok {
		return nil, ErrUnknownOwnerKind
	}
	inScope, err := p.ownerInScope(ctx, p.pool, ownerKind, ownerID, read)
	if err != nil {
		return nil, err
	}
	if !inScope {
		return nil, oc.notFound
	}
	// Resolved once here via ownerArcValueInScope, ambiguity-safe within
	// read (ruling 2, #627): the inst CTEs below used to look the instance
	// row up by name (`where name = $1`), which is a CTE that can hold more
	// than one row once a name is no longer unique, not a scalar subquery,
	// so it never raised SQLSTATE 21000 -- it silently joined properties
	// from every same-named row into one "effective properties" answer
	// instead, a worse failure than an error. Binding the resolved id
	// directly (matched on oc.arcMatch, the same primary-key-equivalent
	// column ownerArcValueInScope itself resolves against) makes inst
	// exactly one row again. The scope-blind ownerArcValue would still leak
	// an out-of-scope row's uuid here even though ownerInScope just passed:
	// that first check narrowing to scope does not help if this next
	// statement re-resolves the same bare name scope-blind.
	arc, err := p.ownerArcValueInScope(ctx, p.pool, ownerKind, ownerID, read)
	if err != nil {
		return nil, err
	}
	effs, err := p.declaredProperties(ctx, oc, ownerKind, ownerID, arc)
	if err != nil {
		return nil, err
	}
	effs, err = p.reconcileProperties(ctx, p.pool, ownerKind, arc, effs)
	if err != nil {
		return nil, err
	}
	return effs, p.fillPropertyOrigins(ctx, ownerKind, arc, effs)
}

// declaredProperties resolves an instance's declared properties: every property
// its classifier's contract declares (value = coalesce(the instance's set value,
// a calc rule's calculated value, the contract default)), plus any ad-hoc
// property the instance sets directly that the contract does not declare, and
// any a calc rule writes on it that nothing declares (#999, #1018), naming the
// rule. An instance with no classifier (a productless
// component, a one-off system) has only the ad-hoc set. The caller has scope-checked
// the instance and resolved arc within the read scope.
//
// The two arms are one UNION so the merge stays in SQL: the contract arm is a left
// join from the contract table, the ad-hoc arm is the instance's values with no
// matching contract row.
func (p *PG) declaredProperties(ctx context.Context, oc ownerContract, ownerKind, ownerID, arc string) ([]EffectiveProperty, error) {
	// The current declared value per property: the latest series row of each
	// (property, instance='') declared series on this owner's arc, a tombstone
	// (JSON-null value) resolving to no value. Shared by every arm. Latest is
	// by `id desc`, insertion order: a declared row carries no caller-supplied
	// ts, so a clock stepping backwards cannot reorder it (seriesOrderSQL, #712).
	declared := fmt.Sprintf(`
		declared as (
			select distinct on (s.property_type_id)
			       s.property_type_id, s.id,
			       `+declaredCurrentExpr+` as value
			from property s
			join inst on s.%[1]s = inst.arc
			where s.instance = '' and s.provenance = 'declared'
			order by s.property_type_id, s.id desc
		)`, oc.arcCol)
	// The calculated value per property (#999, #1018): the latest observed or
	// calculated row of each (property, instance='') series, kept when a calc
	// rule wrote it, with the rule's name and id. A calc rule's output is a
	// key no collection writes, so its latest such row is the rule's. It is
	// the value where nothing declares one, after the declared value and
	// before the contract default.
	calculated := fmt.Sprintf(`
		calculated as (
			select property_type_id, value, source_rule, source_rule_id from (
				select distinct on (s.property_type_id)
				       s.property_type_id,
				       -- A sample's value is text; it reads as the typed value a
				       -- declared one is (observedValueExpr).
				       `+observedValueExpr("s.value", "pt.data_type")+` as value,
				       s.provenance, s.source_rule, s.source_rule_id::text as source_rule_id
				from property s
				join inst on s.%[1]s = inst.arc
				join property_type pt on pt.id = s.property_type_id
				where s.instance = '' and s.provenance in ('observed', 'calculated')
				-- ts leads here, not id: these are observed and calculated rows, whose ts
				-- a caller may supply (seriesOrderSQL, #712).
				order by s.property_type_id, s.ts desc, s.id desc) latest
			where provenance = 'calculated' and source_rule_id is not null
		)`, oc.arcCol)

	// The calculated arm: properties a calc rule writes on the instance that
	// nothing declares (no declared value, no contract row).
	calcArm := func(contract string) string {
		notContract := ""
		if contract != "" {
			notContract = fmt.Sprintf(`and not exists (select 1 from %[1]s c where c.%[2]s = inst.classifier and c.property_type_id = k.property_type_id)`,
				contract, oc.contractKeyCol)
		}
		return `
		union all
		select pr.name, pr.id, pr.label, pr.data_type, false,
		       null::jsonb, null::jsonb, k.value, false, false, null::text, k.source_rule, k.source_rule_id
		from inst
		cross join calculated k
		join property_type pr on pr.id = k.property_type_id
		where not exists (select 1 from declared d where d.property_type_id = k.property_type_id and d.value is not null)
		  ` + notContract
	}

	var q string
	if oc.contractTable == "" {
		// The ad-hoc arms alone when the owner kind has no classifier to inherit
		// from: everything the instance declares, minus tombstoned series, and
		// what a calc rule writes on it.
		q = fmt.Sprintf(`
		with inst as (select %[3]s as arc from %[1]s where %[3]s = $1), %[2]s, %[4]s
		select pr.name as property_type_name, pr.id as property_type_id, pr.label, pr.data_type, false as required,
		       null::jsonb as default_value,
		       d.value as set_value,
		       d.value as effective_value,
		       true as is_set,
		       false as from_contract,
		       d.id::text as value_id,
		       null::text as source_rule, null::text as source_rule_id
		from declared d
		join property_type pr on pr.id = d.property_type_id
		where d.value is not null
		%[5]s
		order by 1`,
			oc.instanceTable, declared, oc.arcMatch, calculated, calcArm(""))
	} else {
		q = fmt.Sprintf(`
		with inst as (
			select %[6]s as arc, %[2]s as classifier from %[1]s where %[6]s = $1
		), %[5]s, %[7]s
		-- The contract arm: what the instance's classifier declares, resolved
		-- against the instance's own current declared value, then a calc
		-- rule's value, then the contract default.
		select pr.name as property_type_name, pr.id as property_type_id, pr.label, pr.data_type, c.required,
		       `+contractDefaultSQL("pr")+`,
		       d.value as set_value,
		       coalesce(d.value, k.value, `+contractDefaultSQL("pr")+`) as effective_value,
		       (d.value is not null) as is_set,
		       true as from_contract,
		       case when d.value is not null then d.id::text end as value_id,
		       case when d.value is null then k.source_rule end, case when d.value is null then k.source_rule_id end
		from inst
		join %[3]s c on c.%[4]s = inst.classifier
		join property_type pr on pr.id = c.property_type_id
		left join declared d on d.property_type_id = c.property_type_id
		left join calculated k on k.property_type_id = c.property_type_id
		union all
		-- The ad-hoc arm: values set directly on the instance for properties the
		-- contract does not declare.
		select pr.name, pr.id, pr.label, pr.data_type, false,
		       null::jsonb,
		       d.value, d.value, true, false, d.id::text, null::text, null::text
		from inst
		cross join declared d
		join property_type pr on pr.id = d.property_type_id
		where d.value is not null
		  and not exists (
			select 1 from %[3]s c
			where c.%[4]s = inst.classifier and c.property_type_id = d.property_type_id
		)
		%[8]s
		order by 1`,
			oc.instanceTable, oc.classifierCol, oc.contractTable, oc.contractKeyCol, declared, oc.arcMatch, calculated, calcArm(oc.contractTable))
	}

	args := []any{arc}
	if oc.contractTable != "" {
		args = append(args, writerclass.ReservedNames())
	}
	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: effective properties %s/%s: %w", ownerKind, ownerID, err)
	}
	defer rows.Close()

	var out []EffectiveProperty
	for rows.Next() {
		var (
			e             EffectiveProperty
			def, set, val []byte
			label         *string // NULL when unset
			valueID       *string // NULL when the property is unset
			rule, ruleID  *string // NULL unless a calc rule's value is the value
		)
		if err := rows.Scan(&e.PropertyTypeName, &e.PropertyTypeID, &label, &e.DataType, &e.Required,
			&def, &set, &val, &e.IsSet, &e.FromContract, &valueID, &rule, &ruleID); err != nil {
			return nil, fmt.Errorf("storage: scan effective property: %w", err)
		}
		if label != nil {
			e.Label = *label
		}
		e.DefaultValue = copyRaw(def)
		e.SetValue = copyRaw(set)
		e.Value = copyRaw(val)
		if valueID != nil {
			e.ValueID = *valueID
		}
		if rule != nil && ruleID != nil {
			e.SourceRule, e.SourceRuleID = *rule, *ruleID
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ownerInScope reports whether the named owner exists and falls within the given
// scope, for any owner kind on the arc. An absent owner is that kind's not-found
// sentinel (nothing to disclose); an existing but out-of-scope owner returns
// inScope=false so each caller picks its own sentinel. An outpost is fleet-wide (not
// scope-tree scoped, like a user), so it is in scope once it exists.
// ownerArcValue resolves an owner reference to the value its arc column stores.
// For every kind that is the entity's primary key: a uuid for the three fleet
// kinds, user_id for an outpost, so a rename never touches the arc.
//
// The reference itself may be either form, since scopedByName resolves a uuid or
// a name; this is only about what gets written.
func (p *PG) ownerArcValue(ctx context.Context, q querier, ownerKind, ownerRef string) (string, error) {
	if b, ok := q.(*batchTx); ok {
		return b.arc(ctx, p, ownerKind, ownerRef)
	}
	switch ownerKind {
	case "component":
		c, err := scopedByName(ctx, q, componentConfig, ownerRef)
		if err != nil {
			return "", err
		}
		return c.ID, nil
	case "system":
		sys, err := scopedByName(ctx, q, systemConfig, ownerRef)
		if err != nil {
			return "", err
		}
		return sys.ID, nil
	case "location":
		l, err := scopedByName(ctx, q, locationConfig, ownerRef)
		if err != nil {
			return "", err
		}
		return l.ID, nil
	case "outpost":
		col := "name"
		if isUUID(ownerRef) {
			col = "user_id"
		}
		var pid string
		if err := q.QueryRow(ctx, `select user_id from outpost where `+col+` = $1`, ownerRef).Scan(&pid); err != nil {
			return "", ErrOutpostNotFound
		}
		return pid, nil
	}
	return ownerRef, nil
}

// ownerArcValueInScope is ownerArcValue's scope-aware twin: ambiguity is
// judged within s, not fleet-wide (ruling 2, #627). Every caller that has
// already scope-checked the same (ownerKind, ownerRef) via ownerInScope must
// resolve the arc value through THIS,
// not the scope-blind ownerArcValue: ownerInScope narrowing to scope first
// does not help if the very next statement re-resolves the same bare name
// scope-blind, which is exactly how EffectiveProperties, EffectiveMetrics,
// SetProperty, ClearProperty, IssueCommand, and CommandSettlement each
// leaked an out-of-scope row's uuid on a name unique to the caller's own
// scope but ambiguous fleet-wide, even after ownerInScope's own fix.
// Outposts have no scope tree (outpost_name_key stays a plain global unique
// constraint, so a bare outpost name is never ambiguous); this delegates to the
// scope-blind resolve for that one kind.
//
// Four of those six no longer resolve a name at all, which is the stronger
// answer to the same problem: the property writes take the id resolveTargetID
// returned (#736), and the two command methods take the id the route resolved
// (#749). A path with one resolve cannot have a second one that disagrees.
func (p *PG) ownerArcValueInScope(ctx context.Context, q querier, ownerKind, ownerRef string, s scope.Set) (string, error) {
	switch ownerKind {
	case "component":
		c, err := scopedByNameInScope(ctx, q, componentConfig, ownerRef, ownerKind, s)
		if err != nil {
			return "", err
		}
		return c.ID, nil
	case "system":
		sys, err := scopedByNameInScope(ctx, q, systemConfig, ownerRef, ownerKind, s)
		if err != nil {
			return "", err
		}
		return sys.ID, nil
	case "location":
		l, err := scopedByNameInScope(ctx, q, locationConfig, ownerRef, ownerKind, s)
		if err != nil {
			return "", err
		}
		return l.ID, nil
	case "outpost":
		return p.ownerArcValue(ctx, q, ownerKind, ownerRef)
	}
	return "", ErrUnknownOwnerKind
}

// isOwnerNotFound reports whether err is one of the owner-kind not-found
// sentinels ownerArcValue can return. Several read paths that build SQL on the
// owner arc (current_values.go's latestValue, settlement.go's settleCheck and
// latestMetricValue) fold this back into their old "nothing yet" result: an
// unknown owner's name used to resolve an inline subquery to no match,
// silently, and a caller that never had to handle a hard not-found error here
// must not start seeing one just because the resolution moved from a
// same-query subquery to an up-front resolve.
func isOwnerNotFound(err error) bool {
	return errors.Is(err, ErrComponentNotFound) || errors.Is(err, ErrSystemNotFound) ||
		errors.Is(err, ErrLocationNotFound) || errors.Is(err, ErrOutpostNotFound)
}

// The three tree kinds resolve through scopedByNameInScope, not
// scopedByName-then-inScopeTree: architect ruling 2 (#627, "scope decides
// before ambiguity does") requires ambiguity to be judged inside s, not
// fleet-wide, because ownerInScope's own read scope s is right here to
// filter with. errAsNotFound preserves the exact external contract (false,
// nil for "exists but outside s", matching the pre-#627 shape every caller
// already converts to its own not-found sentinel) while still letting a
// genuine in-scope collision surface as *ErrAmbiguousName rather than being
// swallowed into a false negative.
func errAsNotFound(err, notFound error) (bool, error) {
	if errors.Is(err, notFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (p *PG) ownerInScope(ctx context.Context, q querier, ownerKind, ownerID string, s scope.Set) (bool, error) {
	switch ownerKind {
	case "component":
		_, err := scopedByNameInScope(ctx, q, componentConfig, ownerID, ownerKind, s)
		return errAsNotFound(err, ErrComponentNotFound)
	case "system":
		_, err := scopedByNameInScope(ctx, q, systemConfig, ownerID, ownerKind, s)
		return errAsNotFound(err, ErrSystemNotFound)
	case "location":
		_, err := scopedByNameInScope(ctx, q, locationConfig, ownerID, ownerKind, s)
		return errAsNotFound(err, ErrLocationNotFound)
	case "outpost":
		// An outpost is not a scope tree, so existence is the whole check.
		var exists bool
		if err := q.QueryRow(ctx, `select exists (select 1 from outpost where name = $1)`, ownerID).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: resolve outpost %q: %w", ownerID, err)
		}
		if !exists {
			return false, ErrOutpostNotFound
		}
		return true, nil
	}
	return false, ErrUnknownOwnerKind
}

// guardOwnerScope is GONE, and its absence is the point (#736, #749). It
// confirmed an owner against ONE set and answered that kind's not-found, which is
// the shape both of the arcs it guarded have now left behind: a write on an owner
// resolves through resolveTargetID's read-then-action split (the property writes),
// or is handed an id its route already resolved that way (the command pair). A
// single-set guard on an owner is what made a readable-but-not-writable row
// answer "not found", so re-introducing one is a decision to make, not a
// convenience to reach for.

// mapPropertyWriteErr turns a foreign-key violation on the value write into a
// caller-meaningful sentinel: the owner or the property does not exist.
func mapPropertyWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "23503" || // foreign_key_violation
		// an unknown property name resolved to null on the not-null arc
		(pgErr.Code == "23502" && pgErr.ColumnName == "property_type_id")) {
		return ErrPropertyRefNotFound
	}
	return fmt.Errorf("storage: set property value: %w", err)
}

// componentIDResolved resolves a component by name to its id and reports whether
// it falls within the given scope, judging ambiguity inside s (ruling 2, #627):
// absent, or present but entirely outside s, is the same (id="", inScope=false,
// err=nil), matching ownerInScope's shape; a genuine collision within s is
// *ErrAmbiguousName. It runs on any querier so it works standalone or inside a
// transaction. Unreached today (no caller); kept consistent with ownerInScope
// so the next caller does not have to rediscover the scope-blind version's
// disclosure bug.
func (p *PG) componentIDResolved(ctx context.Context, q querier, name string, s scope.Set) (id string, inScope bool, err error) {
	c, err := scopedByNameInScope(ctx, q, componentConfig, name, "component", s)
	if errors.Is(err, ErrComponentNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return c.ID, true, nil
}

// copyRaw returns a private copy of a jsonb column, or nil for a SQL NULL, so the
// value does not alias pgx's row buffer.
func copyRaw(b []byte) json.RawMessage {
	if b == nil {
		return nil
	}
	return append(json.RawMessage(nil), b...)
}
