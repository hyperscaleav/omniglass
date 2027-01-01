package storage

import (
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"time"

	"github.com/google/uuid"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/settings"
	"github.com/hyperscaleav/omniglass/internal/tail"
	"github.com/hyperscaleav/omniglass/sim/calendar"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// UnimplementedGateway is a no-op Gateway for tests and codegen stubs that must
// satisfy the interface without a real backend. Embed it and override only the
// methods the case exercises. A new Gateway method lands here once, so stubs do
// not break as the interface grows.
type UnimplementedGateway struct{}

func (UnimplementedGateway) Ping(context.Context) error { return nil }

// ResolveCatalogKey hands the key through, so a stub's handler sees what the
// path carried.
func (UnimplementedGateway) ResolveCatalogKey(_ context.Context, _, _, key string) (string, error) {
	return key, nil
}
func (UnimplementedGateway) ReconcileReservedKeys(context.Context, []string) error { return nil }
func (UnimplementedGateway) UpsertLabelRuleDefault(context.Context, string, string) error {
	return nil
}
func (UnimplementedGateway) ListLabelRules(context.Context) ([]LabelRule, error) { return nil, nil }
func (UnimplementedGateway) GetLabelRule(context.Context, string) (*LabelRule, error) {
	return nil, nil
}
func (UnimplementedGateway) SetLabelRule(context.Context, string, string, string) (*LabelRule, error) {
	return nil, nil
}
func (UnimplementedGateway) PreviewLabelRecompute(context.Context, string, scope.Set, scope.Set) ([]LabelChange, error) {
	return nil, nil
}
func (UnimplementedGateway) RecomputeLabels(context.Context, string, string, scope.Set, scope.Set) ([]LabelChange, error) {
	return nil, nil
}
func (UnimplementedGateway) RenderComponentDraftLabel(context.Context, ComponentLabelDraft, scope.Set, scope.Set, scope.Set, scope.Set, scope.Set) (DraftLabel, error) {
	return DraftLabel{}, nil
}
func (UnimplementedGateway) RenderSystemDraftLabel(context.Context, SystemLabelDraft, scope.Set, scope.Set, scope.Set) (DraftLabel, error) {
	return DraftLabel{}, nil
}
func (UnimplementedGateway) RenderLocationDraftLabel(context.Context, LocationLabelDraft, scope.Set, scope.Set) (DraftLabel, error) {
	return DraftLabel{}, nil
}
func (UnimplementedGateway) UpsertRole(context.Context, Role) error { return nil }
func (UnimplementedGateway) BootstrapOwner(context.Context, OwnerSpec) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) IssueBearerCredential(context.Context, BearerIssue) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) AuthenticateBearer(context.Context, []byte) (*User, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveUserRef(context.Context, string) (string, error) {
	return "", nil
}

func (UnimplementedGateway) ResolveUsername(context.Context, string) (string, error) {
	return "", nil
}

func (UnimplementedGateway) BeginImpersonation(context.Context, string, string, string, time.Duration) (string, *ImpersonationSession, error) {
	return "", nil, nil
}
func (UnimplementedGateway) AuthenticateImpersonation(context.Context, []byte) (*User, string, string, string, error) {
	return nil, "", "", "", nil
}
func (UnimplementedGateway) EndImpersonation(context.Context, string) error { return nil }

func (UnimplementedGateway) EndImpersonationByToken(context.Context, []byte) error { return nil }
func (UnimplementedGateway) AuthenticatePassword(context.Context, string, string) (*User, error) {
	return nil, nil
}
func (UnimplementedGateway) SetPassword(context.Context, string, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) UpdatePersonProfile(context.Context, string, PersonProfilePatch) error {
	return nil
}
func (UnimplementedGateway) ListUsers(context.Context, scope.Set, bool) ([]User, error) {
	return nil, nil
}
func (UnimplementedGateway) GetUser(context.Context, string, scope.Set) (*User, error) {
	return nil, nil
}
func (UnimplementedGateway) CreatePerson(context.Context, string, PersonSpec, scope.Set) (*User, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdatePerson(context.Context, string, string, AdminPersonPatch, scope.Set) (*User, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateGrant(context.Context, string, string, GrantSpec, scope.Set) (*Grant, error) {
	return nil, nil
}
func (UnimplementedGateway) RevokeGrant(context.Context, string, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) CreateGroup(context.Context, string, GroupSpec, scope.Set) (*Group, error) {
	return nil, nil
}
func (UnimplementedGateway) ListGroups(context.Context, scope.Set) ([]Group, error) { return nil, nil }
func (UnimplementedGateway) GetGroup(context.Context, string, scope.Set) (*Group, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateGroup(context.Context, string, string, GroupPatch, scope.Set) (*Group, error) {
	return nil, nil
}
func (UnimplementedGateway) RenameGroup(context.Context, string, string, string, scope.Set, bool) (*Group, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteGroup(context.Context, string, string, scope.Set) error { return nil }
func (UnimplementedGateway) AddGroupMember(context.Context, string, string, string, scope.Set, RoleCover) error {
	return nil
}
func (UnimplementedGateway) RemoveGroupMember(context.Context, string, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListGroupMembers(context.Context, string, scope.Set) ([]GroupMember, error) {
	return nil, nil
}
func (UnimplementedGateway) ListGroupsForUser(context.Context, string, scope.Set) ([]Group, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateGroupGrant(context.Context, string, string, GrantSpec, scope.Set) (*Grant, error) {
	return nil, nil
}
func (UnimplementedGateway) RevokeGroupGrant(context.Context, string, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListGroupGrants(context.Context, string, scope.Set) ([]Grant, error) {
	return nil, nil
}
func (UnimplementedGateway) ListGroupIdPMappings(context.Context, string, scope.Set) ([]GroupIdPMapping, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateGroupIdPMapping(context.Context, string, string, string, string, scope.Set, RoleCover) (*GroupIdPMapping, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteGroupIdPMapping(context.Context, string, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SetUserActive(context.Context, string, string, bool, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ArchiveUser(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) RestoreUser(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) PurgeUser(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SetUserPassword(context.Context, string, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SetOwnAvatar(context.Context, string, string) error { return nil }
func (UnimplementedGateway) ClearOwnAvatar(context.Context, string) error       { return nil }
func (UnimplementedGateway) SetUserAvatar(context.Context, string, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ClearUserAvatar(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) GetPersonAvatar(context.Context, string) (string, bool, error) {
	return "", false, nil
}
func (UnimplementedGateway) GetUserAvatar(context.Context, string, scope.Set) (string, bool, error) {
	return "", false, nil
}
func (UnimplementedGateway) RevokeBearer(context.Context, []byte) error { return nil }
func (UnimplementedGateway) ListBearerCredentials(context.Context, string, []byte) ([]BearerCredential, error) {
	return nil, nil
}
func (UnimplementedGateway) RevokeBearerByID(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) RevokeBearersByPurpose(context.Context, string, string, string) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) RevokeBearersByPurposeExcept(context.Context, string, string, string, [][]byte) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) RegisterOAuthClient(context.Context, string, []string) (OAuthClient, error) {
	return OAuthClient{}, nil
}
func (UnimplementedGateway) GetOAuthClient(context.Context, string) (OAuthClient, bool, error) {
	return OAuthClient{}, false, nil
}
func (UnimplementedGateway) GetOAuthClientByURL(context.Context, string) (OAuthClient, bool, error) {
	return OAuthClient{}, false, nil
}
func (UnimplementedGateway) UpsertOAuthMetadataClient(context.Context, string, string, []string) (OAuthClient, error) {
	return OAuthClient{}, nil
}
func (UnimplementedGateway) CreateOAuthCode(context.Context, OAuthCode) error { return nil }
func (UnimplementedGateway) ConsumeOAuthCode(context.Context, []byte) (OAuthCode, bool, error) {
	return OAuthCode{}, false, nil
}
func (UnimplementedGateway) IssueOAuthToken(context.Context, OAuthTokenIssue) error { return nil }
func (UnimplementedGateway) RefreshOAuthToken(context.Context, OAuthRefresh) (OAuthRefreshOutcome, error) {
	return OAuthRefreshRefused, nil
}
func (UnimplementedGateway) AnyPerson(context.Context) (bool, error)   { return false, nil }
func (UnimplementedGateway) EnsurePlatformGuest(context.Context) error { return nil }
func (UnimplementedGateway) PlatformGuest(context.Context) (*User, error) {
	return nil, ErrGuestUnavailable
}
func (UnimplementedGateway) GuestEnabled(context.Context) (bool, error)      { return false, nil }
func (UnimplementedGateway) TrimSessions(context.Context, string, int) error { return nil }
func (UnimplementedGateway) ListRoles(context.Context) ([]Role, error)       { return nil, nil }
func (UnimplementedGateway) ListAuditLog(context.Context, AuditFilter, scope.Set) ([]AuditEntry, error) {
	return nil, nil
}
func (UnimplementedGateway) WriteAuthEventFor(context.Context, string, string, string, string) error {
	return nil
}
func (UnimplementedGateway) WriteAuthEvent(context.Context, string, string) error { return nil }
func (UnimplementedGateway) UpsertLocationType(context.Context, LocationType) error {
	return nil
}
func (UnimplementedGateway) ListLocationTypes(context.Context) ([]LocationType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetLocationType(context.Context, string) (*LocationType, error) {
	return nil, nil
}
func (UnimplementedGateway) RestoreLocationType(context.Context, string, string) (*LocationType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateLocationType(context.Context, string, LocationType) (*LocationType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateLocationType(context.Context, string, string, LocationTypePatch) (*LocationType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteLocationType(context.Context, string, string) error { return nil }
func (UnimplementedGateway) LocationPaths(context.Context, []string, scope.Set) (map[string][]FleetAbove, error) {
	return nil, nil
}
func (UnimplementedGateway) InheritedLocations(context.Context, []string) (map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) SharedBeyondReach(context.Context, []string, scope.Set) (map[string]bool, error) {
	return nil, nil
}
func (UnimplementedGateway) InScopeIDs(context.Context, string, []string, scope.Set) (map[string]bool, error) {
	return nil, nil
}

func (UnimplementedGateway) ComponentNames(context.Context, []string) (map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) UpstreamThroughs(context.Context, [][2]string) (map[[2]string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) EntityLabels(context.Context, []string) (map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ReasonReads(context.Context, []string, scope.Set) (map[string]bool, error) {
	return nil, nil
}
func (UnimplementedGateway) RootAlarms(context.Context, []string) (map[string]RootAlarm, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveActionTarget(context.Context, string, string, scope.Set, scope.Set) (string, error) {
	return "", nil
}
func (UnimplementedGateway) ListLocations(context.Context, scope.Set) ([]Location, error) {
	return nil, nil
}
func (UnimplementedGateway) GetLocation(context.Context, string, scope.Set) (*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateLocation(context.Context, string, LocationSpec, scope.Set, scope.Set) (*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateLocation(context.Context, string, string, LocationPatch, scope.Set, scope.Set) (*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) RenameLocation(context.Context, string, string, string, scope.Set, scope.Set, bool) (*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) MoveLocation(context.Context, string, string, LocationMove, scope.Set, scope.Set) (*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) ResetLocationName(context.Context, string, string, scope.Set, scope.Set) (*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) LocationNameTaken(context.Context, string, *string, scope.Set) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) DeleteLocation(context.Context, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) UpsertStandard(context.Context, Standard) error { return nil }
func (UnimplementedGateway) CreateStandardFromTemplate(context.Context, string, StandardFromTemplate) (*Standard, error) {
	return nil, nil
}
func (UnimplementedGateway) ListStandards(context.Context) ([]Standard, error) {
	return nil, nil
}
func (UnimplementedGateway) GetStandard(context.Context, string) (*Standard, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateStandard(context.Context, string, Standard) (*Standard, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateStandard(context.Context, string, string, StandardPatch) (*Standard, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteStandard(context.Context, string, string) error { return nil }
func (UnimplementedGateway) ListSystems(context.Context, scope.Set) ([]System, error) {
	return nil, nil
}
func (UnimplementedGateway) GetSystem(context.Context, string, scope.Set) (*System, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateSystem(context.Context, string, SystemSpec, scope.Set, scope.Set, scope.Set) (*System, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateSystem(context.Context, string, string, SystemPatch, scope.Set, scope.Set) (*System, error) {
	return nil, nil
}
func (UnimplementedGateway) RenameSystem(context.Context, string, string, string, scope.Set, scope.Set, bool) (*System, error) {
	return nil, nil
}
func (UnimplementedGateway) MoveSystem(context.Context, string, string, SystemMove, scope.Set, scope.Set, scope.Set) (*System, error) {
	return nil, nil
}
func (UnimplementedGateway) ResetSystemName(context.Context, string, string, scope.Set, scope.Set) (*System, error) {
	return nil, nil
}
func (UnimplementedGateway) SystemNameTaken(context.Context, string, *string, *string, scope.Set, scope.Set) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) DeleteSystem(context.Context, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListComponents(context.Context, scope.Set) ([]Component, error) {
	return nil, nil
}
func (UnimplementedGateway) GetComponent(context.Context, string, scope.Set) (*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) ListComponentEndpoints(context.Context, string) ([]ComponentEndpoint, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateComponent(context.Context, string, ComponentSpec, scope.Set, scope.Set, scope.Set, scope.Set, scope.Set) (*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateComponent(context.Context, string, string, ComponentPatch, scope.Set, scope.Set) (*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) RenameComponent(context.Context, string, string, string, scope.Set, scope.Set, bool) (*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) MoveComponent(context.Context, string, string, ComponentMove, scope.Set, scope.Set, scope.Set) (*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) ResetComponentName(context.Context, string, string, scope.Set, scope.Set) (*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentNameTaken(context.Context, string, *string, *string, scope.Set, scope.Set) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) DeleteBlockersOf(context.Context, string, string, func(string) scope.Set) (*DeleteBlockers, error) {
	return &DeleteBlockers{}, nil
}
func (UnimplementedGateway) DeleteComponent(context.Context, string, string, scope.Set, scope.Set, Edits) error {
	return nil
}
func (UnimplementedGateway) PreviewDeleteComponent(context.Context, string, scope.Set, scope.Set, Edits) (HistoryLost, error) {
	return HistoryLost{}, nil
}
func (UnimplementedGateway) PreviewDeleteOutpost(context.Context, string, scope.Set, scope.Set, Edits) (HistoryLost, error) {
	return HistoryLost{}, nil
}
func (UnimplementedGateway) ListEndpoints(context.Context, scope.Set) ([]Endpoint, error) {
	return nil, nil
}
func (UnimplementedGateway) GetEndpoint(context.Context, string, scope.Set) (*Endpoint, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateEndpoint(context.Context, string, EndpointSpec, scope.Set) (*Endpoint, error) {
	return nil, nil
}
func (UnimplementedGateway) RetryEndpoint(context.Context, string, string, RetryPin, scope.Set, scope.Set) (*Endpoint, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateEndpoint(context.Context, string, string, EndpointPatch, scope.Set, scope.Set) (*Endpoint, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteEndpoint(context.Context, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListTasks(context.Context, scope.Set) ([]Task, error) {
	return nil, nil
}
func (UnimplementedGateway) GetTask(context.Context, string, scope.Set) (*Task, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertPropertyType(context.Context, PropertyType) error {
	return nil
}
func (UnimplementedGateway) ListPropertyTypes(context.Context) ([]PropertyType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertEventType(context.Context, EventType) error { return nil }
func (UnimplementedGateway) ListEventTypes(context.Context) ([]EventType, error) {
	return nil, nil
}
func (UnimplementedGateway) CatalogFingerprint(context.Context) (string, error) {
	return "", nil
}
func (UnimplementedGateway) CommandTargetedProperties(context.Context) (map[string]bool, error) {
	return nil, nil
}

func (UnimplementedGateway) GetEventType(context.Context, string) (*EventType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateEventType(context.Context, string, EventTypeSpec) (*EventType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateEventType(context.Context, string, string, EventTypePatch) (*EventType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteEventType(context.Context, string, string) error {
	return nil
}
func (UnimplementedGateway) UpsertCommandType(context.Context, CommandType) error { return nil }
func (UnimplementedGateway) ListCommandTypes(context.Context) ([]CommandType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetCommandType(context.Context, string) (*CommandType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateCommandType(context.Context, string, CommandTypeSpec) (*CommandType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateCommandType(context.Context, string, string, CommandTypePatch) (*CommandType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteCommandType(context.Context, string, string) error {
	return nil
}
func (UnimplementedGateway) PowerFeeders(context.Context, string) ([]string, error) {
	return nil, nil
}

func (UnimplementedGateway) ComponentPower(context.Context, string, scope.Set) (*ComponentPower, error) {
	return nil, nil
}

func (UnimplementedGateway) IssueComponentCommand(context.Context, string, string, string, string, json.RawMessage, json.RawMessage, scope.Set) (*Command, error) {
	return nil, nil
}
func (UnimplementedGateway) IssueCommand(context.Context, string, string, string, string, string, json.RawMessage, json.RawMessage) (*Command, error) {
	return nil, nil
}
func (UnimplementedGateway) CommandSettlement(context.Context, string, string, string, string) (Settlement, error) {
	return "", nil
}
func (UnimplementedGateway) GetComponentCommand(context.Context, string, int64, scope.Set) (*CommandRecord, error) {
	return nil, nil
}
func (UnimplementedGateway) ListComponentCommands(context.Context, string, CommandFilter, scope.Set) ([]CommandRecord, error) {
	return nil, nil
}
func (UnimplementedGateway) GetPropertyType(context.Context, string) (*PropertyType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreatePropertyType(context.Context, string, PropertyTypeSpec) (*PropertyType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdatePropertyType(context.Context, string, string, PropertyTypePatch) (*PropertyType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeletePropertyType(context.Context, string, string) error {
	return nil
}
func (UnimplementedGateway) UpsertMetricType(context.Context, MetricType) error {
	return nil
}
func (UnimplementedGateway) ListMetricTypes(context.Context) ([]MetricType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetMetricType(context.Context, string) (*MetricType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateMetricType(context.Context, string, MetricTypeSpec) (*MetricType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateMetricType(context.Context, string, string, MetricTypePatch) (*MetricType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteMetricType(context.Context, string, string) error {
	return nil
}
func (UnimplementedGateway) InsertMetricSamples(context.Context, KeyWriter, []MetricSampleWrite) error {
	return nil
}
func (UnimplementedGateway) LatestMetric(context.Context, string, string) (*MetricSample, error) {
	return nil, nil
}
func (UnimplementedGateway) LatestMetricInstance(context.Context, string, string, string) (*MetricSample, error) {
	return nil, nil
}
func (UnimplementedGateway) InsertPropertySamples(context.Context, KeyWriter, []PropertySampleWrite) error {
	return nil
}
func (UnimplementedGateway) LatestProperty(context.Context, string, string, string) (*PropertySample, error) {
	return nil, nil
}
func (UnimplementedGateway) EndpointKeyPin(context.Context, string, string, string) (string, error) {
	return "", nil
}
func (UnimplementedGateway) PropertyTransitions(context.Context, string, string, string, time.Duration) ([]PropertySample, error) {
	return nil, nil
}
func (UnimplementedGateway) StampEndpointsSeen(context.Context, []string) error {
	return nil
}
func (UnimplementedGateway) ComponentHealth(context.Context, string) (string, error) {
	return "", nil
}
func (UnimplementedGateway) InsertEvents(context.Context, KeyWriter, []EventWrite) error {
	return nil
}
func (UnimplementedGateway) ListComponentEvents(context.Context, string, HistoryRange, int, EventFilter) ([]Event, error) {
	return nil, nil
}
func (UnimplementedGateway) InsertLogLines(context.Context, []LogLineWrite) error {
	return nil
}
func (UnimplementedGateway) InsertOutpostLogs(context.Context, []OutpostLogWrite) error {
	return nil
}
func (UnimplementedGateway) LandBatch(context.Context, IngestBatch) (LandResult, error) {
	return LandResult{}, nil
}
func (UnimplementedGateway) RecordTermedBatch(context.Context, TermedBatch) error {
	return nil
}
func (UnimplementedGateway) PruneTelemetryReceipts(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) CountTelemetryReceipts(context.Context, string, time.Time, time.Time, time.Time, time.Time) (ReceiptWindow, error) {
	return ReceiptWindow{}, nil
}
func (UnimplementedGateway) ListClosedLoopPollTargets(context.Context) ([]ClosedLoopPollTarget, error) {
	return nil, nil
}
func (UnimplementedGateway) ListComponentLogSources(context.Context, string, HistoryRange, bool) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ListComponentLogs(context.Context, string, HistoryRange, int, LogFilter) ([]LogLine, error) {
	return nil, nil
}
func (UnimplementedGateway) ReportedValues(context.Context, string, int, scope.Set, scope.Set, ...ReportedOwner) (ReportedValues, error) {
	return ReportedValues{}, nil
}
func (UnimplementedGateway) ReportedEvents(context.Context, string, HistoryRange, int, scope.Set, scope.Set, ...ReportedOwner) (ReportedEvents, error) {
	return ReportedEvents{}, nil
}
func (UnimplementedGateway) ReportedLogs(context.Context, string, HistoryRange, int, LogFilter, scope.Set, scope.Set, ...ReportedOwner) (ReportedLogs, error) {
	return ReportedLogs{}, nil
}
func (UnimplementedGateway) ListOutpostLogs(context.Context, string, HistoryRange, int) ([]LogLine, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateOutpost(context.Context, string, OutpostSpec, scope.Set, scope.Set) (*Outpost, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateOutpost(context.Context, string, string, OutpostPatch, scope.Set, scope.Set, scope.Set) (*Outpost, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteOutpost(context.Context, string, string, scope.Set, scope.Set, Edits, SecretUse) error {
	return nil
}
func (UnimplementedGateway) EnsurePlatform(context.Context) error {
	return nil
}
func (UnimplementedGateway) ServerCollectionEnabled(context.Context) (bool, error) {
	return true, nil
}
func (UnimplementedGateway) EnsureServerComponent(context.Context, string) (string, error) {
	return "", nil
}
func (UnimplementedGateway) SetEnrollmentToken(context.Context, string, string, string, scope.Set) (*Outpost, error) {
	return nil, nil
}
func (UnimplementedGateway) ClaimOutpost(context.Context, string, string) (*Outpost, error) {
	return nil, nil
}
func (UnimplementedGateway) AuthenticateOutpost(context.Context, string, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) UseEnrollmentToken(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) OutpostKeyHolds(context.Context, string, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) OutpostKeys(context.Context) (map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) RecordHeartbeat(context.Context, string, string) error { return nil }
func (UnimplementedGateway) RecordOrphanedBatches(context.Context, string, int64, time.Time) error {
	return nil
}
func (UnimplementedGateway) OutpostWorklist(context.Context, string) (Worklist, error) {
	return Worklist{}, nil
}
func (UnimplementedGateway) PendingOutpostCommands(context.Context, string) ([]CommandDelivery, error) {
	return nil, nil
}
func (UnimplementedGateway) RecordCommandExecution(context.Context, string, int64, string, string) error {
	return nil
}

func (UnimplementedGateway) RecordUnansweredExecution(context.Context, string, int64, string, string) error {
	return nil
}
func (UnimplementedGateway) RecordListedExecution(context.Context, string, int64, string, string, bool) error {
	return nil
}
func (UnimplementedGateway) OpenCommandRuns(context.Context, string) ([]CommandRun, error) {
	return nil, nil
}
func (UnimplementedGateway) SweepCommandSettlements(context.Context) error { return nil }

func (UnimplementedGateway) LinkRelated(context.Context) error { return nil }

func (UnimplementedGateway) ListRelated(context.Context, []string, []int64, scope.Set, scope.Set) (RelatedTo, error) {
	return RelatedTo{}, nil
}
func (UnimplementedGateway) GetSimImpairment(context.Context, string) (impair.Impairment, error) {
	return impair.Impairment{}, nil
}
func (UnimplementedGateway) SetSimImpairment(context.Context, string, string, impair.Impairment, ...SimAlso) (impair.Impairment, error) {
	return impair.Impairment{}, nil
}
func (UnimplementedGateway) SimMeetings(context.Context, time.Duration) ([]SimMeeting, error) {
	return nil, nil
}
func (UnimplementedGateway) StartSimMeeting(context.Context, string, calendar.Room, calendar.HandMeeting) (SimMeeting, error) {
	return SimMeeting{}, nil
}
func (UnimplementedGateway) SetSimMeetingAttendees(context.Context, string, calendar.Room, time.Time, int) (SimMeeting, error) {
	return SimMeeting{}, nil
}
func (UnimplementedGateway) EndSimMeeting(context.Context, string, calendar.Room, time.Time) (SimMeeting, error) {
	return SimMeeting{}, nil
}
func (UnimplementedGateway) ComponentsNamed(context.Context, []string) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentSimOutpost(context.Context, string) (string, error) {
	return "", nil
}

func (UnimplementedGateway) SplitSimDevices(context.Context, []string) ([]SimDevice, error) {
	return nil, nil
}
func (UnimplementedGateway) SimAddressesInUse(context.Context) (map[string]bool, error) {
	return nil, nil
}
func (UnimplementedGateway) AuditSimOperation(context.Context, string, string, any) error { return nil }
func (UnimplementedGateway) CreateSimSystem(context.Context, string, SimSystemSpec, PlanScopes) (*SimSystem, error) {
	return nil, nil
}
func (UnimplementedGateway) CreatePlan(context.Context, string, Plan, PlanScopes) (*Planned, error) {
	return nil, nil
}
func (UnimplementedGateway) CheckPlanReach(context.Context, []PlannedSystem, PlanScopes) error {
	return nil
}
func (UnimplementedGateway) BatchCreatePlannedSystems(context.Context, string, []PlannedSystem, PlanScopes, bool) ([]PlannedSystemResult, error) {
	return nil, nil
}
func (UnimplementedGateway) BatchCreateLocations(context.Context, string, []LocationSpec, scope.Set, scope.Set, bool) ([]*Location, error) {
	return nil, nil
}
func (UnimplementedGateway) BatchCreateSystems(context.Context, string, []SystemSpec, scope.Set, scope.Set, scope.Set, bool) ([]*System, error) {
	return nil, nil
}
func (UnimplementedGateway) BatchCreateComponents(context.Context, string, []ComponentSpec, scope.Set, scope.Set, scope.Set, scope.Set, scope.Set, bool) ([]*Component, error) {
	return nil, nil
}
func (UnimplementedGateway) WithSimAddressLock(_ context.Context, fn func() error) error {
	return fn()
}
func (UnimplementedGateway) WithSystemCountLock(_ context.Context, fn func() error) error {
	return fn()
}
func (UnimplementedGateway) OutpostsSimDevices(context.Context, []string, scope.Set, scope.Set) (map[string][]SimDevice, error) {
	return nil, nil
}
func (UnimplementedGateway) OutpostSimDevices(context.Context, string, scope.Set, scope.Set) ([]SimDevice, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentPlaces(context.Context, []string, scope.Set, scope.Set) (map[string]ComponentPlace, error) {
	return nil, nil
}
func (UnimplementedGateway) WorklistChanges(context.Context) (<-chan string, error) {
	return nil, nil
}
func (UnimplementedGateway) PusherSimImpairments(context.Context, []string) (map[string]impair.Impairment, error) {
	return nil, nil
}
func (UnimplementedGateway) OutpostSimWebhooks(context.Context, string) (map[string]SimWebhook, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveTaskOwner(context.Context, string, string) (TaskOwner, bool, error) {
	return TaskOwner{}, false, nil
}
func (UnimplementedGateway) GoneTasks(context.Context, []string) (map[string]bool, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveTaskOwners(context.Context, string, []string) (map[string]TaskOwner, error) {
	return nil, nil
}
func (UnimplementedGateway) GetOutpost(context.Context, string, scope.Set) (*Outpost, error) {
	return nil, nil
}
func (UnimplementedGateway) ListOutpostEndpoints(context.Context, string, scope.Set, scope.Set) (*OutpostEndpoints, error) {
	return nil, nil
}
func (UnimplementedGateway) ListOutposts(context.Context, scope.Set) ([]Outpost, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertVendor(context.Context, Vendor) error    { return nil }
func (UnimplementedGateway) ListVendors(context.Context) ([]Vendor, error) { return nil, nil }
func (UnimplementedGateway) GetVendor(context.Context, string) (*Vendor, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateVendor(context.Context, string, Vendor) (*Vendor, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateVendor(context.Context, string, string, VendorPatch) (*Vendor, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteVendor(context.Context, string, string) error { return nil }
func (UnimplementedGateway) UpsertDriver(context.Context, Driver) error         { return nil }
func (UnimplementedGateway) ListDrivers(context.Context) ([]Driver, error)      { return nil, nil }
func (UnimplementedGateway) GetDriver(context.Context, string) (*Driver, error) {
	return nil, nil
}
func (UnimplementedGateway) DriverKeyLists(context.Context, []Driver) (map[string]driver.KeyLists, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateDriver(context.Context, string, Driver) (*Driver, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateDriver(context.Context, string, string, DriverPatch) (*Driver, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteDriver(context.Context, string, string) error { return nil }

func (UnimplementedGateway) UpsertComponentType(context.Context, ComponentType) (uuid.UUID, error) {
	return uuid.Nil, nil
}
func (UnimplementedGateway) ListComponentTypes(context.Context) ([]ComponentType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetComponentType(context.Context, string) (*ComponentType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateComponentType(context.Context, string, ComponentType) (*ComponentType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateComponentType(context.Context, string, string, ComponentTypePatch) (*ComponentType, error) {
	return nil, nil
}
func (UnimplementedGateway) RestoreComponentType(context.Context, string, string) (*ComponentType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteComponentType(context.Context, string, string) error { return nil }
func (UnimplementedGateway) ResolveTypeFacts(context.Context, uuid.UUID) (string, string, string, []string, error) {
	return "", "", "", nil, nil
}
func (UnimplementedGateway) TypeIsWithin(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return false, nil
}

func (UnimplementedGateway) UpsertSystemType(context.Context, SystemType) (uuid.UUID, error) {
	return uuid.Nil, nil
}
func (UnimplementedGateway) ListSystemTypes(context.Context) ([]SystemType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetSystemType(context.Context, string) (*SystemType, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateSystemType(context.Context, string, SystemType) (*SystemType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateSystemType(context.Context, string, string, SystemTypePatch) (*SystemType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteSystemType(context.Context, string, string) error { return nil }
func (UnimplementedGateway) ResolveSystemTypeFacts(context.Context, uuid.UUID) (string, string, string, error) {
	return "", "", "", nil
}

func (UnimplementedGateway) UpsertProduct(context.Context, Product) error    { return nil }
func (UnimplementedGateway) ListProducts(context.Context) ([]Product, error) { return nil, nil }
func (UnimplementedGateway) ListProductsDeclaring(context.Context, string, string) ([]Product, error) {
	return nil, nil
}
func (UnimplementedGateway) GetProduct(context.Context, string) (*Product, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateProduct(context.Context, string, Product) (*Product, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateProduct(context.Context, string, string, ProductPatch) (*Product, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteProduct(context.Context, string, string) error { return nil }
func (UnimplementedGateway) RenameCatalog(context.Context, string, string, string, string) (string, error) {
	return "", nil
}
func (UnimplementedGateway) UpsertSecretType(context.Context, SecretType) error { return nil }
func (UnimplementedGateway) ListSecretTypes(context.Context) ([]SecretType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetSecretType(context.Context, string) (*SecretType, error) {
	return nil, nil
}
func (UnimplementedGateway) ListSecrets(context.Context, scope.Set, scope.Set) ([]Secret, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateSecret(context.Context, string, SecretSpec, scope.Set, scope.Set) (*Secret, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateSecret(context.Context, string, string, SecretPatch, scope.Set, scope.Set, scope.Set, bool) (*Secret, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteSecret(context.Context, string, string, scope.Set, scope.Set, scope.Set, bool) error {
	return nil
}
func (UnimplementedGateway) RevealSecret(context.Context, string, string, scope.Set, scope.Set, scope.Set) (map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) CopySecret(context.Context, string, string, scope.Set, scope.Set, scope.Set) (map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveSecrets(context.Context, string, scope.Set, scope.Set) ([]ResolvedSecret, error) {
	return nil, nil
}
func (UnimplementedGateway) ListVariables(context.Context, scope.Set) ([]Variable, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateVariable(context.Context, string, VariableSpec, scope.Set) (*Variable, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateVariable(context.Context, string, string, VariablePatch, scope.Set, scope.Set, bool) (*Variable, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteVariable(context.Context, string, string, scope.Set, scope.Set, bool) error {
	return nil
}
func (UnimplementedGateway) ResolveVariables(context.Context, string, scope.Set) ([]ResolvedVariable, error) {
	return nil, nil
}
func (UnimplementedGateway) SetOutpostBinding(context.Context, string, string, string, *string, OutpostChoice, scope.Set, scope.Set, bool, SecretUse) (*OutpostBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteOutpostBinding(context.Context, string, string, string, scope.Set, scope.Set, bool, SecretUse) error {
	return nil
}
func (UnimplementedGateway) ListOutpostBindings(context.Context, scope.Set, scope.Set, bool) ([]OutpostBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolvePlacement(context.Context, string, scope.Set) (*ResolvedPlacement, error) {
	return nil, nil
}
func (UnimplementedGateway) ListProductProperties(context.Context, string) ([]ProductProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertProductProperty(context.Context, string, ProductPropertySpec) error {
	return nil
}
func (UnimplementedGateway) SetProductProperty(context.Context, string, string, ProductPropertySpec) (*ProductProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteProductProperty(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) SetProperty(context.Context, string, string, string, string, string, json.RawMessage, scope.Set, scope.Set) (*Property, error) {
	return nil, nil
}
func (UnimplementedGateway) ClearProperty(context.Context, string, string, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) EffectiveProperties(context.Context, string, string, scope.Set) ([]EffectiveProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) ListProductMetrics(context.Context, string) ([]ProductMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertProductMetric(context.Context, string, ProductMetricSpec) error {
	return nil
}
func (UnimplementedGateway) SetProductMetric(context.Context, string, string, ProductMetricSpec) (*ProductMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteProductMetric(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) ListStandardMetrics(context.Context, string) ([]StandardMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertStandardMetric(context.Context, string, StandardMetricSpec) error {
	return nil
}
func (UnimplementedGateway) SetStandardMetric(context.Context, string, string, StandardMetricSpec) (*StandardMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteStandardMetric(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) ListLocationTypeMetrics(context.Context, string) ([]LocationTypeMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertLocationTypeMetric(context.Context, string, LocationTypeMetricSpec) error {
	return nil
}
func (UnimplementedGateway) SetLocationTypeMetric(context.Context, string, string, LocationTypeMetricSpec) (*LocationTypeMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteLocationTypeMetric(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) EffectiveMetrics(context.Context, string, string, scope.Set) ([]EffectiveMetric, error) {
	return nil, nil
}
func (UnimplementedGateway) LatestValue(context.Context, string, string, string, string, string, scope.Set) (*CurrentValue, error) {
	return nil, nil
}
func (UnimplementedGateway) PruneSamples(context.Context, string, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) EnsureMetricPartitions(context.Context) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) DropMetricPartitions(context.Context, time.Time) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) SummarizeMetricPartitions(context.Context) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) CompactMetricTrends(context.Context, int, int) (TrendCompaction, error) {
	return TrendCompaction{}, nil
}
func (UnimplementedGateway) CompactMetricBlocks(context.Context, BlockFold) (BlockCompaction, error) {
	return BlockCompaction{}, nil
}
func (UnimplementedGateway) PruneMetricTrends(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) CompactPropertyStateTrends(context.Context, int, int) (TrendCompaction, error) {
	return TrendCompaction{}, nil
}
func (UnimplementedGateway) PrunePropertyStateTrends(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) PruneCalcFoldHours(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) MetricPartitions(context.Context) ([]MetricPartition, error) {
	return nil, nil
}
func (UnimplementedGateway) RetentionStatus(context.Context) (RetentionStatus, error) {
	return RetentionStatus{}, nil
}
func (UnimplementedGateway) PruneSamplesOfType(context.Context, string, string, int, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) RetentionOverrides(context.Context) ([]TypeRetention, error) {
	return nil, nil
}
func (UnimplementedGateway) SetMetricTypeRetention(context.Context, string, string, *int) (*MetricType, error) {
	return nil, nil
}
func (UnimplementedGateway) SetPropertyTypeRetention(context.Context, string, string, *int) (*PropertyType, error) {
	return nil, nil
}
func (UnimplementedGateway) PruneLogs(context.Context, string, string, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) RetentionWindows(context.Context) (settings.RetentionSettings, error) {
	return settings.RetentionSettings{}, nil
}
func (UnimplementedGateway) RecordWebhookCounts(context.Context, []WebhookCount) error {
	return nil
}
func (UnimplementedGateway) CapacitySettings(context.Context) (settings.CapacitySettings, error) {
	return settings.CapacitySettings{}, nil
}

func (UnimplementedGateway) CollectionSettings(context.Context) (settings.CollectionSettings, error) {
	return settings.CollectionSettings{}, nil
}
func (UnimplementedGateway) DatabaseSettings(context.Context) (settings.DatabaseSettings, error) {
	return settings.DatabaseSettings{}, nil
}
func (UnimplementedGateway) AgentSettings(context.Context) (settings.AgentSettings, error) {
	return settings.AgentSettings{}, nil
}
func (UnimplementedGateway) RecordPlatformMetrics(context.Context, []PlatformMetric) error {
	return nil
}
func (UnimplementedGateway) LandSeededHealth(context.Context, string, []SeededHealthTransition) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) LandSeededAlarms(context.Context, string, []SeededAlarm) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) PlatformMetricInstancesAt(context.Context, string, string, float64) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) StampRuleSweep(context.Context, string) error   { return nil }
func (UnimplementedGateway) MarkServerSeen(context.Context, string) error   { return nil }
func (UnimplementedGateway) ReleaseRuleSweep(context.Context, string) error { return nil }
func (UnimplementedGateway) ServerSweepAges(context.Context, time.Duration) ([]ServerSweepAge, error) {
	return nil, nil
}
func (UnimplementedGateway) HeartbeatSettings(context.Context) (settings.HeartbeatSettings, error) {
	return settings.HeartbeatSettings{}, nil
}
func (UnimplementedGateway) HeartbeatTarget(context.Context, string) (*TargetSend, error) {
	return nil, nil
}
func (UnimplementedGateway) PlatformAlarmCount(context.Context) (int, error) { return 0, nil }
func (UnimplementedGateway) AuditHeartbeat(context.Context, string, bool, int, string) error {
	return nil
}
func (UnimplementedGateway) QueueForecastInputs(context.Context, time.Time) (QueueForecastInputs, error) {
	return QueueForecastInputs{}, nil
}

func (UnimplementedGateway) SeedPlatformVariable(context.Context, string, string, string, json.RawMessage) error {
	return nil
}

func (UnimplementedGateway) ComponentIsService(context.Context, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) RecordHeardAges(context.Context) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) RecordPresencePass(context.Context) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) OutpostCheckins(context.Context) ([]OutpostCheckin, error) {
	return nil, nil
}
func (UnimplementedGateway) CommandQueueHealth(context.Context, time.Time) (CommandQueueRead, error) {
	return CommandQueueRead{}, nil
}
func (UnimplementedGateway) ListTags(context.Context) ([]Tag, error) {
	return nil, nil
}
func (UnimplementedGateway) DistinctTagValues(context.Context, string) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateTag(context.Context, string, TagSpec, scope.Set) (*Tag, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateTag(context.Context, string, string, TagPatch, scope.Set) (*Tag, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteTag(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SetTagBinding(context.Context, string, string, string, *string, string, scope.Set, scope.Set) (*TagBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteTagBinding(context.Context, string, string, string, *string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListEntityTags(context.Context, string, *string, scope.Set) ([]TagBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveTags(context.Context, string, string, scope.Set, scope.Set) ([]ResolvedTag, error) {
	return nil, nil
}
func (UnimplementedGateway) EffectiveTags(context.Context, string, []string) (map[string]map[string]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ListFiles(context.Context, bool) ([]File, error) { return nil, nil }
func (UnimplementedGateway) GetFile(context.Context, string, bool) (*File, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateFile(context.Context, string, FileSpec, bool) (*File, error) {
	return nil, nil
}
func (UnimplementedGateway) DownloadFile(context.Context, string, bool) (*File, []byte, error) {
	return nil, nil, nil
}
func (UnimplementedGateway) DeleteFile(context.Context, string, string, bool) error { return nil }
func (UnimplementedGateway) GetSettingBindings(context.Context, string) ([]SettingBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertSettingBinding(context.Context, string, string, string, map[string]any, []string) (*SettingBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) MergePatchSettingBinding(context.Context, string, string, string, map[string]any) (*SettingBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteSettingBinding(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) DeleteAllSettingBindings(context.Context, string, string) error {
	return nil
}
func (UnimplementedGateway) Close() {}

func (UnimplementedGateway) ListStandardProperties(context.Context, string) ([]StandardProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertStandardProperty(context.Context, string, StandardPropertySpec) error {
	return nil
}
func (UnimplementedGateway) SetStandardProperty(context.Context, string, string, StandardPropertySpec) (*StandardProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteStandardProperty(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) ListLocationTypeProperties(context.Context, string) ([]LocationTypeProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertLocationTypeProperty(context.Context, string, LocationTypePropertySpec) error {
	return nil
}
func (UnimplementedGateway) SetLocationTypeProperty(context.Context, string, string, LocationTypePropertySpec) (*LocationTypeProperty, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteLocationTypeProperty(context.Context, string, string, string) error {
	return nil
}

func (UnimplementedGateway) EffectiveSlots(context.Context, string, scope.Set, scope.Set) ([]EffectiveSlot, error) {
	return nil, nil
}
func (UnimplementedGateway) ListMembers(context.Context, string, scope.Set, scope.Set) ([]Member, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentMemberships(context.Context, string, scope.Set, scope.Set) ([]Member, error) {
	return nil, nil
}
func (UnimplementedGateway) AddMember(context.Context, string, string, string, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) RemoveMember(context.Context, string, string, string, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SetPrimaryMember(context.Context, string, string, string, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) CreateComponentDependency(context.Context, string, string, ComponentDependencySpec, scope.Set, scope.Set) (*ComponentDependency, error) {
	return &ComponentDependency{}, nil
}
func (UnimplementedGateway) ListComponentDependencies(context.Context, string, scope.Set) (*ComponentDependencyList, error) {
	return &ComponentDependencyList{}, nil
}
func (UnimplementedGateway) ComponentPorts(context.Context, string, scope.Set, scope.Set) ([]Port, error) {
	return nil, nil
}
func (UnimplementedGateway) SeedConnectionCatalog(context.Context, []connection.Medium, []connection.Protocol, []connection.Kind) error {
	return nil
}
func (UnimplementedGateway) ReconcilePortTypes(context.Context, []connection.PortType) error {
	return nil
}
func (UnimplementedGateway) DiscoverSwitchPorts(context.Context, time.Time) (DependencyDiscovery, error) {
	return DependencyDiscovery{}, nil
}
func (UnimplementedGateway) DeleteComponentDependency(context.Context, string, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) AssignSlot(context.Context, string, string, string, string, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) UnassignSlot(context.Context, string, string, string, string, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) AssignChildSystem(context.Context, string, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) UnassignChildSystem(context.Context, string, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SwapPositions(context.Context, string, string, string, int, int, scope.Set, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListSystemSlots(context.Context, string, string) ([]SystemSlot, error) {
	return nil, nil
}
func (UnimplementedGateway) SetSystemSlot(context.Context, string, string, string, SystemSlotSpec) (*SystemSlot, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteSystemSlot(context.Context, string, string, string, string) error {
	return nil
}
func (UnimplementedGateway) ResolveAlternate(context.Context, string, string, string) (string, error) {
	return "", nil
}
func (UnimplementedGateway) DeleteChoice(context.Context, string, string, string, string) error {
	return nil
}
func (UnimplementedGateway) DeleteAlternate(context.Context, string, string, string, string, string) error {
	return nil
}
func (UnimplementedGateway) RaiseAlarm(context.Context, string, string, AlarmSpec) (*Alarm, error) {
	return nil, nil
}
func (UnimplementedGateway) ClearAlarm(context.Context, string, string, string) error { return nil }
func (UnimplementedGateway) AlarmTimeline(context.Context, string, string, RecipientView) ([]AlarmTimelineEntry, error) {
	return nil, nil
}
func (UnimplementedGateway) AcknowledgeAlarm(context.Context, string, string, string) (*Alarm, error) {
	return nil, nil
}
func (UnimplementedGateway) SnoozeAlarm(context.Context, string, string, string, time.Duration) (*Alarm, error) {
	return nil, nil
}
func (UnimplementedGateway) UnsnoozeAlarm(context.Context, string, string, string) (*Alarm, error) {
	return nil, nil
}
func (UnimplementedGateway) EndExpiredSnoozes(context.Context, int) (int, error) { return 0, nil }
func (UnimplementedGateway) ListAlarms(context.Context, string, AlarmFilter) ([]Alarm, error) {
	return nil, nil
}
func (UnimplementedGateway) SystemHealth(context.Context, string, HealthRange, scope.Set, scope.Set) (*HealthReport, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentHealthReport(context.Context, string, HealthRange, scope.Set) (*HealthReport, error) {
	return nil, nil
}
func (UnimplementedGateway) SystemHealths(context.Context, scope.Set) ([]SystemHealthEntry, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentHealths(context.Context, []string, scope.Set) ([]ComponentHealthEntry, error) {
	return nil, nil
}
func (UnimplementedGateway) LocationHealth(context.Context, string, HealthRange, scope.Set, scope.Set) (*HealthReport, error) {
	return nil, nil
}

func (UnimplementedGateway) FleetProjection(context.Context, scope.Set, scope.Set, scope.Set) (*FleetView, error) {
	return nil, nil
}

func (UnimplementedGateway) SearchFleet(context.Context, string, int, scope.Set, scope.Set, scope.Set) (*FleetSearchResult, error) {
	return &FleetSearchResult{}, nil
}

func (UnimplementedGateway) CountProductComponents(context.Context, string) (int, error) {
	return 0, nil
}

func (UnimplementedGateway) CatalogStructure(context.Context) (capacity.CatalogSnapshot, error) {
	return capacity.CatalogSnapshot{}, nil
}

func (UnimplementedGateway) CapacityInputs(context.Context) (*CapacityInputs, error) {
	return &CapacityInputs{SystemsByType: map[string]int{}}, nil
}

func (UnimplementedGateway) PlatformView(context.Context, scope.Set, scope.Set, scope.Set) (*PlatformView, error) {
	return nil, nil
}

func (UnimplementedGateway) ReadWindowedValue(context.Context, WindowedRead) (*WindowedValue, error) {
	return nil, nil
}

func (UnimplementedGateway) ReadViews(context.Context, []ViewBinding) (ViewSnapshot, error) {
	return ViewSnapshot{}, nil
}

func (UnimplementedGateway) ResolveViewEntities(context.Context, ViewBinding) ([]ViewEntity, error) {
	return nil, nil
}

func (UnimplementedGateway) ViewTail() *tail.Hub { return nil }

func (UnimplementedGateway) RecordServerIdentity(context.Context, string, string, time.Time) error {
	return nil
}

func (UnimplementedGateway) ListSystemEvents(context.Context, string, HistoryRange, int, EventFilter, scope.Set) ([]Event, error) {
	return nil, nil
}

func (UnimplementedGateway) ListSystemAlarms(context.Context, string, AlarmRange, int, scope.Set, scope.Set) ([]Alarm, error) {
	return nil, nil
}

func (UnimplementedGateway) ListFleetAlarms(context.Context, scope.Set, scope.Set, AlarmFilter, int) ([]Alarm, string, error) {
	return nil, "", nil
}

func (UnimplementedGateway) ListSystemLogSources(context.Context, string, HistoryRange, scope.Set) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ListSystemLogs(context.Context, string, HistoryRange, int, LogFilter, scope.Set) ([]LogLine, error) {
	return nil, nil
}

func (UnimplementedGateway) ListMetricSeries(context.Context, string, string, string, time.Duration, int) ([]MetricSample, error) {
	return nil, nil
}

func (UnimplementedGateway) ListMetricSeriesRange(context.Context, string, string, string, SeriesRange) ([]MetricSample, error) {
	return nil, nil
}

func (UnimplementedGateway) ListPropertySeries(context.Context, string, string, string, time.Duration, int) ([]PropertySample, error) {
	return nil, nil
}

func (UnimplementedGateway) ListMetricBuckets(context.Context, string, string, string, *string, time.Duration, time.Duration) (MetricBuckets, error) {
	return MetricBuckets{}, nil
}

func (UnimplementedGateway) ListPropertyBuckets(context.Context, string, string, string, *string, time.Duration, time.Duration) (PropertyBuckets, error) {
	return PropertyBuckets{}, nil
}

func (UnimplementedGateway) PropertyCarriedIn(context.Context, string, string, string, *string, time.Duration) (*string, error) {
	return nil, nil
}

func (UnimplementedGateway) UpsertSeverityLevel(context.Context, SeverityLevel) error { return nil }
func (UnimplementedGateway) ListSeverityLevels(context.Context) ([]SeverityLevel, error) {
	return nil, nil
}
func (UnimplementedGateway) GetSeverityLevel(context.Context, string) (*SeverityLevel, error) {
	return nil, ErrSeverityLevelNotFound
}
func (UnimplementedGateway) CreateSeverityLevel(context.Context, string, SeverityLevel, scope.Set) (*SeverityLevel, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateSeverityLevel(context.Context, string, string, SeverityLevelPatch, scope.Set) (*SeverityLevel, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteSeverityLevel(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) UpsertSchedule(context.Context, Schedule) error { return nil }
func (UnimplementedGateway) ListSchedules(context.Context) ([]Schedule, error) {
	return nil, nil
}
func (UnimplementedGateway) GetSchedule(context.Context, string) (*Schedule, error) {
	return nil, ErrScheduleNotFound
}
func (UnimplementedGateway) CreateSchedule(context.Context, string, Schedule, scope.Set) (*Schedule, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateSchedule(context.Context, string, string, SchedulePatch, scope.Set) (*Schedule, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteSchedule(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) SetServiceHours(context.Context, string, string, string, string, scope.Set, scope.Set, bool) (*ServiceHours, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteServiceHours(context.Context, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) EnsurePlatformServiceHours(context.Context, string) error { return nil }
func (UnimplementedGateway) GetPlatformServiceHours(context.Context) (*ServiceHours, error) {
	return nil, ErrServiceHoursNotFound
}
func (UnimplementedGateway) ResolveServiceHours(context.Context, string, string, scope.Set) (*ResolvedServiceHours, error) {
	return nil, nil
}
func (UnimplementedGateway) ListEventRules(context.Context, scope.Set) ([]EventRule, error) {
	return nil, nil
}
func (UnimplementedGateway) GetEventRule(context.Context, string, scope.Set) (*EventRule, error) {
	return nil, ErrEventRuleNotFound
}
func (UnimplementedGateway) CreateEventRule(context.Context, string, EventRuleSpec, scope.Set) (*EventRule, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateEventRule(context.Context, string, string, EventRulePatch, scope.Set) (*EventRule, error) {
	return nil, nil
}
func (UnimplementedGateway) RenameEventRule(context.Context, string, string, string, scope.Set) (*EventRule, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteEventRule(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListEventRuleBindings(context.Context, string, scope.Set) ([]EventRuleBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) GetEventRuleBinding(context.Context, string, string, scope.Set) (*EventRuleBinding, error) {
	return nil, ErrEventRuleBindingNotFound
}
func (UnimplementedGateway) CreateEventRuleBinding(context.Context, string, string, EventRuleBindingSpec, scope.Set, scope.Set) (*EventRuleBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateEventRuleBinding(context.Context, string, string, string, EventRuleBindingPatch, scope.Set, scope.Set) (*EventRuleBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteEventRuleBinding(context.Context, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) EffectiveEventRulesForProduct(context.Context, string) ([]EffectiveEventRule, error) {
	return nil, nil
}
func (UnimplementedGateway) EffectiveEventRulesForComponent(context.Context, string, scope.Set) ([]EffectiveEventRule, error) {
	return nil, nil
}
func (UnimplementedGateway) BindOfficialEventRules(context.Context, string, []string) error {
	return nil
}
func (UnimplementedGateway) UnboundOfficialEventRules(context.Context) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) ListCalcRules(context.Context, string) ([]CalcRule, error) {
	return nil, nil
}
func (UnimplementedGateway) GetCalcRule(context.Context, string, string) (*CalcRule, error) {
	return nil, ErrCalcRuleNotFound
}
func (UnimplementedGateway) CreateCalcRule(context.Context, string, CalcRuleSpec, scope.Set) (*CalcRule, error) {
	return nil, ErrCalcRuleInvalid
}
func (UnimplementedGateway) UpdateCalcRule(context.Context, string, string, string, CalcRulePatch, scope.Set) (*CalcRule, error) {
	return nil, ErrCalcRuleNotFound
}
func (UnimplementedGateway) RenameCalcRule(context.Context, string, string, string, string, scope.Set) (*CalcRule, error) {
	return nil, ErrCalcRuleNotFound
}
func (UnimplementedGateway) DrainCalcPending(context.Context, int) (CalcDrain, error) {
	return CalcDrain{}, nil
}

func (UnimplementedGateway) CalcTick(context.Context) (CalcDrain, error) {
	return CalcDrain{}, nil
}
func (UnimplementedGateway) CalcRuleCounts(context.Context, scope.Set, scope.Set) (map[string]CalcCounts, error) {
	return map[string]CalcCounts{}, nil
}
func (UnimplementedGateway) CalcRuleState(context.Context, string, string, scope.Set, scope.Set, int) (*CalcRuleLive, error) {
	return nil, ErrCalcRuleNotFound
}
func (UnimplementedGateway) PreviewCalcRule(context.Context, CalcRuleSpec, scope.Set, scope.Set) (*CalcPreview, error) {
	return nil, ErrCalcRuleInvalid
}
func (UnimplementedGateway) DeleteCalcRule(context.Context, string, string, string, scope.Set) error {
	return ErrCalcRuleNotFound
}
func (UnimplementedGateway) ListCalcRuleBindings(context.Context, string, string, scope.Set) ([]CalcRuleBinding, error) {
	return nil, ErrCalcRuleNotFound
}
func (UnimplementedGateway) GetCalcRuleBinding(context.Context, string, string, string, scope.Set) (*CalcRuleBinding, error) {
	return nil, ErrCalcRuleBindingNotFound
}
func (UnimplementedGateway) CreateCalcRuleBinding(context.Context, string, string, string, CalcRuleBindingSpec, scope.Set, scope.Set, scope.Set) (*CalcRuleBinding, error) {
	return nil, ErrCalcRuleNotFound
}
func (UnimplementedGateway) UpdateCalcRuleBinding(context.Context, string, string, string, string, CalcRuleBindingPatch, scope.Set, scope.Set, scope.Set) (*CalcRuleBinding, error) {
	return nil, ErrCalcRuleBindingNotFound
}
func (UnimplementedGateway) DeleteCalcRuleBinding(context.Context, string, string, string, string, scope.Set, scope.Set) error {
	return ErrCalcRuleBindingNotFound
}
func (UnimplementedGateway) EffectiveCalcRulesForPoint(context.Context, string, string) ([]EffectiveCalcRule, error) {
	return nil, nil
}
func (UnimplementedGateway) EffectiveCalcRulesForOwner(context.Context, string, string, scope.Set) ([]EffectiveCalcRule, error) {
	return nil, nil
}
func (UnimplementedGateway) RuleBindOptions(context.Context, string, string, string, scope.Set) ([]string, error) {
	return nil, nil
}
func (UnimplementedGateway) SweepEventRules(context.Context, time.Time) error { return nil }
func (UnimplementedGateway) ReconcileEventRules(context.Context, *RuleReconcileState) error {
	return nil
}

// A gateway that does not implement the lease store holds no lease, so no job
// runs on its clock.
func (UnimplementedGateway) TakeLease(context.Context, string, string, time.Duration, time.Duration) (int64, time.Time, time.Duration, bool, error) {
	return 0, time.Time{}, 0, false, nil
}
func (UnimplementedGateway) RenewLease(context.Context, string, string, int64, time.Duration, *time.Duration) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) ReleaseLease(context.Context, string, string, int64) error { return nil }
func (UnimplementedGateway) ReadLease(context.Context, string) (Lease, bool, error) {
	return Lease{}, false, nil
}
func (UnimplementedGateway) EndTableInstances(context.Context, time.Time) (TableInstanceEnds, error) {
	return TableInstanceEnds{}, nil
}
func (UnimplementedGateway) EndInstance(context.Context, string, string, string, *InstanceTableRef, scope.Set, scope.Set) (*EndedInstance, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentInstances(context.Context, string, string, scope.Set) ([]KeyInstances, error) {
	return nil, nil
}
func (UnimplementedGateway) UpsertEventRule(context.Context, EventRuleSpec) error { return nil }
func (UnimplementedGateway) UpsertOfficialSystemEventRules(context.Context, []SystemEventRuleSpec) error {
	return nil
}
func (UnimplementedGateway) ResolveSampleKey(context.Context, string) (SampleKeyRef, error) {
	return SampleKeyRef{}, ErrSampleKeyNotFound
}
func (UnimplementedGateway) SampleKeyType(context.Context, string) (rules.Lane, string, error) {
	return "", "", ErrSampleKeyNotFound
}

func (UnimplementedGateway) PreviewEventRule(context.Context, RulePreviewSpec, scope.Set) (*RulePreview, error) {
	return nil, ErrEventRuleNotFound
}

func (UnimplementedGateway) EventRuleState(context.Context, string, scope.Set) (*EventRuleLive, error) {
	return nil, ErrEventRuleNotFound
}

func (UnimplementedGateway) ResolveWebhook(context.Context, []byte) (*WebhookTarget, error) {
	return nil, ErrWebhookNotFound
}
func (UnimplementedGateway) RotateWebhookToken(context.Context, string, string, scope.Set, scope.Set) (*Endpoint, error) {
	return nil, ErrEndpointNotFound
}
func (UnimplementedGateway) GetEndpointWebhook(context.Context, string) (*EndpointWebhook, error) {
	return nil, ErrEndpointNotFound
}
func (UnimplementedGateway) RecordWebhookRefusals(context.Context, []WebhookRefusal) error {
	return nil
}
func (UnimplementedGateway) RecordUnclaimedSources(context.Context, []UnclaimedSource) error {
	return nil
}
func (UnimplementedGateway) ListUnclaimedSources(context.Context) ([]UnclaimedSource, error) {
	return nil, nil
}
func (UnimplementedGateway) ResolveRecordOwners(context.Context, map[string][]IdentityKey) (map[string]*IdentityResolution, error) {
	return nil, nil
}
func (UnimplementedGateway) SettleRecordValues(context.Context) error { return nil }
func (UnimplementedGateway) PruneUnmatchedRecords(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (UnimplementedGateway) PruneRecords(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) MatchRecords(context.Context) (MatchResult, error) {
	return MatchResult{}, nil
}
func (UnimplementedGateway) ComparedRecordFields(context.Context) (map[string]bool, error) {
	return nil, nil
}
func (UnimplementedGateway) ListUnmatchedRecords(context.Context, string, scope.Set, scope.Set) ([]UnmatchedRecord, error) {
	return nil, nil
}
func (UnimplementedGateway) ListApprovals(context.Context, ApprovalFilter, ApprovalScopes) ([]Approval, error) {
	return nil, nil
}
func (UnimplementedGateway) ApproveApprovals(context.Context, string, []ApprovalDecision, ApprovalScopes) ([]ApprovalResult, error) {
	return nil, nil
}
func (UnimplementedGateway) RejectApprovals(context.Context, string, []string, ApprovalScopes) ([]ApprovalResult, error) {
	return nil, nil
}
func (UnimplementedGateway) ClaimUnclaimedSource(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) DriverSpecFindings(context.Context, []byte) ([]driver.Finding, error) {
	return nil, nil
}
func (UnimplementedGateway) PlanDriverPreview(context.Context, string, PreviewInput) (*PreviewPlan, error) {
	return nil, nil
}
func (UnimplementedGateway) PlanEndpointRun(context.Context, string, string, string, scope.Set, scope.Set) (*EndpointPoll, error) {
	return nil, nil
}
func (UnimplementedGateway) ComponentEndpointNames(context.Context, string) ([]string, error) {
	return nil, nil
}

func (UnimplementedGateway) UpsertNotificationType(context.Context, NotificationType) error {
	return nil
}
func (UnimplementedGateway) UpsertNotificationTarget(context.Context, NotificationTargetSpec) error {
	return nil
}
func (UnimplementedGateway) UpsertActionRule(context.Context, ActionRuleSpec) error { return nil }
func (UnimplementedGateway) ListNotificationTypes(context.Context) ([]NotificationType, error) {
	return nil, nil
}
func (UnimplementedGateway) GetNotificationType(context.Context, string) (*NotificationType, error) {
	return nil, ErrNotificationTypeNotFound
}
func (UnimplementedGateway) CreateNotificationType(context.Context, string, NotificationTypeSpec) (*NotificationType, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateNotificationType(context.Context, string, string, NotificationTypePatch) (*NotificationType, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteNotificationType(context.Context, string, string) error { return nil }
func (UnimplementedGateway) PreviewNotificationType(context.Context, string, string, string, string, *string, *string) (*NotificationPreview, error) {
	return nil, ErrNotificationTypeNotFound
}

func (UnimplementedGateway) ListDashboards(context.Context) ([]Dashboard, error) { return nil, nil }
func (UnimplementedGateway) GetDashboard(context.Context, string) (*Dashboard, error) {
	return nil, ErrDashboardNotFound
}
func (UnimplementedGateway) CreateDashboard(context.Context, string, DashboardSpec, scope.Set) (*Dashboard, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateDashboard(context.Context, string, string, scope.Set, func(*Dashboard) error) (*Dashboard, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteDashboard(context.Context, string, string, scope.Set) error {
	return nil
}

func (UnimplementedGateway) ListNotificationTargets(context.Context, scope.Set) ([]NotificationTarget, error) {
	return nil, nil
}
func (UnimplementedGateway) GetNotificationTarget(context.Context, string, scope.Set) (*NotificationTarget, error) {
	return nil, ErrNotificationTargetNotFound
}
func (UnimplementedGateway) CreateNotificationTarget(context.Context, string, NotificationTargetSpec, scope.Set, SecretUse, PeopleUse) (*NotificationTarget, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateNotificationTarget(context.Context, string, string, NotificationTargetPatch, scope.Set, SecretUse) (*NotificationTarget, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteNotificationTarget(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) RevealNotificationTargetURL(context.Context, string, string, scope.Set) (string, error) {
	return "", ErrNotificationTargetNotFound
}
func (UnimplementedGateway) TargetForTest(context.Context, string, scope.Set) (*TargetSend, error) {
	return nil, ErrNotificationTargetNotFound
}
func (UnimplementedGateway) AuditTargetTest(context.Context, string, string, int, bool, string) error {
	return nil
}
func (UnimplementedGateway) EgressPolicy(context.Context) (egress.Policy, error) {
	return egress.Policy{}, nil
}

func (UnimplementedGateway) ExplainAlarm(context.Context, string, string, scope.Set) (*Alarm, []CorrelationVerdict, error) {
	return nil, nil, ErrAlarmNotFound
}

func (UnimplementedGateway) ListCorrelationRules(context.Context) ([]CorrelationRule, error) {
	return nil, nil
}
func (UnimplementedGateway) GetCorrelationRule(context.Context, string) (*CorrelationRule, error) {
	return nil, ErrCorrelationRuleNotFound
}
func (UnimplementedGateway) CreateCorrelationRule(context.Context, string, CorrelationRuleSpec, scope.Set, scope.Set) (*CorrelationRule, error) {
	return nil, ErrCorrelationRuleNotFound
}
func (UnimplementedGateway) UpsertCorrelationRules(context.Context, []CorrelationRuleSpec) error {
	return nil
}
func (UnimplementedGateway) UpdateCorrelationRule(context.Context, string, string, CorrelationRulePatch, CorrelationInclude, scope.Set) (*CorrelationRule, error) {
	return nil, ErrCorrelationRuleNotFound
}
func (UnimplementedGateway) DeleteCorrelationRule(context.Context, string, string, CorrelationInclude, scope.Set) error {
	return ErrCorrelationRuleNotFound
}
func (UnimplementedGateway) PreviewCorrelationRule(context.Context, CorrelationRuleChange, scope.Set, *RecipientView) (*CorrelationRulePreview, error) {
	return nil, ErrCorrelationRuleNotFound
}
func (UnimplementedGateway) CheckCorrelationWhen(context.Context, string, bool) (*CorrelationWhenCheck, error) {
	return &CorrelationWhenCheck{}, nil
}
func (UnimplementedGateway) ListActionRules(context.Context) ([]ActionRule, error) { return nil, nil }
func (UnimplementedGateway) GetActionRule(context.Context, string) (*ActionRule, error) {
	return nil, ErrActionRuleNotFound
}
func (UnimplementedGateway) CreateActionRule(context.Context, string, ActionRuleSpec, scope.Set) (*ActionRule, error) {
	return nil, nil
}
func (UnimplementedGateway) UpdateActionRule(context.Context, string, string, ActionRulePatch, scope.Set) (*ActionRule, error) {
	return nil, nil
}
func (UnimplementedGateway) DeleteActionRule(context.Context, string, string, scope.Set) error {
	return nil
}
func (UnimplementedGateway) ListNotifications(context.Context, NotificationFilter, scope.Set, scope.Set, RecipientView) ([]Notification, error) {
	return nil, nil
}
func (UnimplementedGateway) GetNotification(context.Context, string, scope.Set, scope.Set, RecipientView) (*Notification, error) {
	return nil, ErrNotificationNotFound
}
func (UnimplementedGateway) RetryNotification(context.Context, string, string, scope.Set, scope.Set, scope.Set, RecipientView) (*Notification, error) {
	return nil, ErrNotificationNotFound
}
func (UnimplementedGateway) ListInbox(context.Context, string, InboxFilter, scope.Set, scope.Set) (*Inbox, error) {
	return &Inbox{Notifications: []Notification{}}, nil
}
func (UnimplementedGateway) MarkInboxRead(context.Context, string, string, string, scope.Set, scope.Set) (*Notification, error) {
	return nil, ErrNotificationNotFound
}
func (UnimplementedGateway) MarkInboxAllRead(context.Context, string, string, scope.Set, scope.Set) (int, error) {
	return 0, nil
}
func (UnimplementedGateway) DeliverNext(context.Context, SendFunc) (bool, error) { return false, nil }
func (UnimplementedGateway) NotificationBacklog(context.Context) (int, error)    { return 0, nil }

func (UnimplementedGateway) MailRelay(context.Context) (*MailRelay, string, error) {
	return nil, "no mail relay is configured", nil
}
func (UnimplementedGateway) MergePatchNotificationSettings(context.Context, string, map[string]any, SecretUse) (*SettingBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) OmnibotModel(context.Context) (*OmnibotModelConfig, error) {
	return nil, nil
}
func (UnimplementedGateway) MergePatchAssistantSettings(context.Context, string, map[string]any, SecretUse) (*SettingBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) SSOProvider(context.Context, string) (*SSOProvider, error) {
	return nil, nil
}
func (UnimplementedGateway) SSOProviders(context.Context) ([]string, error) { return nil, nil }
func (UnimplementedGateway) MergePatchSSOSettings(context.Context, string, map[string]any, SecretUse) (*SettingBinding, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateOIDCState(context.Context, OIDCState) error { return nil }
func (UnimplementedGateway) ConsumeOIDCState(context.Context, []byte) (*OIDCState, error) {
	return nil, ErrOIDCStateNotFound
}
func (UnimplementedGateway) LinkIdentity(context.Context, string, string, string) (*IdentityLink, error) {
	return nil, ErrUserNotFound
}
func (UnimplementedGateway) UnlinkIdentity(context.Context, string, string, string) error {
	return ErrIdentityLinkNotFound
}
func (UnimplementedGateway) ListIdentityLinks(context.Context, string) ([]IdentityLink, error) {
	return nil, nil
}
func (UnimplementedGateway) SignInByIdentity(context.Context, SSOSignIn) (*User, time.Time, error) {
	return nil, time.Time{}, ErrIdentityNotLinked
}
func (UnimplementedGateway) LinksToRecheck(context.Context, string) ([]LinkRecheck, error) {
	return nil, nil
}
func (UnimplementedGateway) ClaimLinkRecheck(context.Context, string, time.Duration) (LinkRecheck, bool, error) {
	return LinkRecheck{}, false, nil
}
func (UnimplementedGateway) ReleaseLinkRecheck(context.Context, string, time.Time) error { return nil }
func (UnimplementedGateway) AcceptLinkRefresh(context.Context, string, time.Time, string, time.Duration, *IdPGroups) error {
	return nil
}
func (UnimplementedGateway) RevokeLink(context.Context, string, time.Time, string) (int, error) {
	return 0, nil
}

func (UnimplementedGateway) ListPersonalRules(context.Context, string) ([]ActionRule, error) {
	return []ActionRule{}, nil
}
func (UnimplementedGateway) GetPersonalRule(context.Context, string, string) (*ActionRule, error) {
	return nil, ErrActionRuleNotFound
}
func (UnimplementedGateway) CreatePersonalRule(context.Context, string, string, PersonalRuleSpec) (*ActionRule, error) {
	return nil, ErrActionRuleNotFound
}
func (UnimplementedGateway) UpdatePersonalRule(context.Context, string, string, string, PersonalRulePatch) (*ActionRule, error) {
	return nil, ErrActionRuleNotFound
}
func (UnimplementedGateway) DeletePersonalRule(context.Context, string, string, string) error {
	return ErrActionRuleNotFound
}
func (UnimplementedGateway) TestPersonalRule(context.Context, string, string, RuleDraft, scope.Set, int) ([]RuleMatch, error) {
	return nil, ErrActionRuleNotFound
}
func (UnimplementedGateway) CreateAssistantConversation(context.Context, string, string, string) (*AssistantConversation, error) {
	return nil, ErrAssistantConversationNotFound
}
func (UnimplementedGateway) ListAssistantConversations(context.Context, string) ([]AssistantConversation, error) {
	return []AssistantConversation{}, nil
}
func (UnimplementedGateway) GetAssistantConversation(context.Context, string, string) (*AssistantConversation, []AssistantMessage, error) {
	return nil, nil, ErrAssistantConversationNotFound
}
func (UnimplementedGateway) AppendAssistantMessages(context.Context, string, string, string, AssistantAppend) (*AssistantConversation, error) {
	return nil, ErrAssistantConversationNotFound
}
func (UnimplementedGateway) ClaimAssistantRun(context.Context, string, string, AssistantRunClaim) error {
	return ErrAssistantConversationNotFound
}
func (UnimplementedGateway) ReleaseAssistantRun(context.Context, string, string, string) error {
	return nil
}
func (UnimplementedGateway) TakeAssistantCall(context.Context, string, string, string, string, string, bool) error {
	return ErrAssistantConversationNotFound
}
func (UnimplementedGateway) DeleteAssistantConversation(context.Context, string, string, string) error {
	return ErrAssistantConversationNotFound
}
func (UnimplementedGateway) PruneEndedInstances(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) PruneAssistantConversations(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}
func (UnimplementedGateway) AssistantSettings(context.Context) (settings.AssistantSettings, error) {
	return settings.AssistantSettings{}, nil
}
func (UnimplementedGateway) SetRuleOptOut(context.Context, string, string, string, bool) (*ActionRule, error) {
	return nil, ErrActionRuleNotFound
}

func (UnimplementedGateway) EnsureMachine(context.Context, string, string) (string, error) {
	return "", nil
}
func (UnimplementedGateway) SetMachineToken(context.Context, string, string, []byte, string) (bool, error) {
	return false, nil
}
func (UnimplementedGateway) EnsureRole(context.Context, string, Role) error { return nil }

func (UnimplementedGateway) AssignSlotWith(context.Context, string, string, string, string, AssignOptions, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}

func (UnimplementedGateway) SetSlotOverride(context.Context, string, string, string, SlotOverrideSpec, scope.Set, scope.Set) error {
	return nil
}

func (UnimplementedGateway) SetAssignmentRoute(context.Context, string, string, string, string, string, scope.Set, scope.Set, scope.Set, scope.Set) error {
	return nil
}

func (UnimplementedGateway) ListSystemEventRules(context.Context, scope.Set) ([]SystemEventRule, error) {
	return nil, nil
}

func (UnimplementedGateway) CountSystemEventRuleState(context.Context, *SystemEventRule, scope.Set) error {
	return nil
}

func (UnimplementedGateway) GetSystemEventRule(context.Context, string) (*SystemEventRule, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) CreateSystemEventRule(context.Context, string, SystemEventRuleSpec, scope.Set) (*SystemEventRule, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) UpdateSystemEventRule(context.Context, string, string, SystemEventRuleSpec, scope.Set) (*SystemEventRule, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) RenameSystemEventRule(context.Context, string, string, string, scope.Set) (*SystemEventRule, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) SystemEventRuleState(context.Context, string, scope.Set, scope.Set) (*SystemEventRuleLive, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) DeleteSystemEventRule(context.Context, string, string, scope.Set) error {
	return nil
}

func (UnimplementedGateway) PreviewSystemEventRule(context.Context, SystemEventRulePreviewSpec, scope.Set, scope.Set, scope.Set) (*SystemEventRulePreviewSet, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) ListSystemEventRuleBindings(context.Context, string, scope.Set) ([]SystemEventRuleBinding, error) {
	return nil, nil
}

func (UnimplementedGateway) GetSystemEventRuleBinding(context.Context, string, string, scope.Set) (*SystemEventRuleBinding, error) {
	return nil, ErrSystemEventRuleBindingNotFound
}

func (UnimplementedGateway) CreateSystemEventRuleBinding(context.Context, string, string, SystemEventRuleBindingSpec, scope.Set, scope.Set, scope.Set) (*SystemEventRuleBinding, error) {
	return nil, ErrSystemEventRuleNotFound
}

func (UnimplementedGateway) UpdateSystemEventRuleBinding(context.Context, string, string, string, SystemEventRuleBindingPatch, scope.Set, scope.Set, scope.Set) (*SystemEventRuleBinding, error) {
	return nil, ErrSystemEventRuleBindingNotFound
}

func (UnimplementedGateway) DeleteSystemEventRuleBinding(context.Context, string, string, string, scope.Set, scope.Set) error {
	return nil
}

func (UnimplementedGateway) EffectiveSystemEventRulesForStandard(context.Context, string) ([]EffectiveSystemEventRule, error) {
	return nil, nil
}

func (UnimplementedGateway) EffectiveSystemEventRulesForSystem(context.Context, string, scope.Set) ([]EffectiveSystemEventRule, error) {
	return nil, nil
}

func (UnimplementedGateway) AcknowledgeSystemAlarm(context.Context, string, string, string) (*Alarm, error) {
	return nil, ErrAlarmNotFound
}

func (UnimplementedGateway) SnoozeSystemAlarm(context.Context, string, string, string, time.Duration) (*Alarm, error) {
	return nil, ErrAlarmNotFound
}

func (UnimplementedGateway) UnsnoozeSystemAlarm(context.Context, string, string, string) (*Alarm, error) {
	return nil, ErrAlarmNotFound
}

func (UnimplementedGateway) ResolveLocationPlacement(context.Context, string, scope.Set) (*ResolvedPlacement, error) {
	return nil, nil
}

func (UnimplementedGateway) ReconcileRelationshipTypes(context.Context, []relationship.Type) error {
	return nil
}
func (UnimplementedGateway) ListRelationshipTypes(context.Context) ([]relationship.Type, error) {
	return nil, nil
}
func (UnimplementedGateway) CreateRelationship(context.Context, string, RelationshipSpec, RelationshipScopes) (*Relationship, error) {
	return nil, nil
}
func (UnimplementedGateway) ListRelationships(context.Context, RelationshipFilter, RelationshipScopes) (*RelationshipList, error) {
	return nil, nil
}
func (UnimplementedGateway) ListSystemRelationships(context.Context, string, RelationshipScopes) (*RelationshipList, error) {
	return nil, nil
}
func (UnimplementedGateway) ListComponentRelationships(context.Context, string, string, RelationshipScopes) (*RelationshipList, error) {
	return nil, nil
}
func (UnimplementedGateway) EndRelationship(context.Context, string, string, RelationshipScopes) error {
	return nil
}
func (UnimplementedGateway) PurgeRelationship(context.Context, string, string, RelationshipScopes) error {
	return nil
}

func (UnimplementedGateway) ListStandardConnections(context.Context, string) ([]StandardConnection, error) {
	return nil, nil
}

func (UnimplementedGateway) CreateStandardConnection(context.Context, string, string, StandardConnectionSpec) (*StandardConnection, error) {
	return nil, nil
}

func (UnimplementedGateway) UpdateStandardConnection(context.Context, string, string, string, *string, *string) (*StandardConnection, error) {
	return nil, nil
}

func (UnimplementedGateway) DeleteStandardConnection(context.Context, string, string, string) error {
	return nil
}

func (UnimplementedGateway) ListSystemConnections(context.Context, string, scope.Set, scope.Set) ([]SystemConnection, error) {
	return nil, nil
}

func (UnimplementedGateway) SetSystemConnectionChoice(context.Context, string, string, string, *ConnectionChoice, scope.Set, scope.Set, scope.Set, ConnectionScopes) ([]SystemConnection, error) {
	return nil, nil
}
func (UnimplementedGateway) ApplySystemConnections(context.Context, string, string, scope.Set, scope.Set, scope.Set, ConnectionScopes) ([]SystemConnection, error) {
	return nil, nil
}

func (UnimplementedGateway) ListMemberSystems(context.Context, string, scope.Set) ([]MemberSystem, error) {
	return nil, nil
}
func (UnimplementedGateway) AddMemberSystem(context.Context, string, string, string, scope.Set, scope.Set) error {
	return nil
}
func (UnimplementedGateway) RemoveMemberSystem(context.Context, string, string, string, scope.Set, scope.Set) error {
	return nil
}
