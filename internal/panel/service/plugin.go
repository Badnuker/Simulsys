package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/jsonschema"
	"simulsys/internal/shared/semver"
	"simulsys/internal/shared/uuidv7"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrForbidden    = errors.New("forbidden")
	ErrPluginInUse  = errors.New("plugin is referenced by existing problems or problem revisions")
)

var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// Canonical custom Plugin UI Slot names and report_viewer rendering modes.
const (
	UISlotProblemEditor = "problem_editor"
	UISlotAnswerInput   = "answer_input"
	UISlotReportViewer  = "report_viewer"

	UISlotModeAugment = "augment"
	UISlotModeReplace = "replace"
)

// UISlotSpec declares a single sandboxed custom frontend slot in Plugin Manifest ui_slots.
type UISlotSpec struct {
	Entry     string `json:"entry"`
	Mode      string `json:"mode,omitempty"`
	NeedsWASM bool   `json:"needs_wasm,omitempty"`
}

// UISlotsManifest represents the validated set of custom frontend slots in a Plugin Manifest.
type UISlotsManifest struct {
	ProblemEditor *UISlotSpec `json:"problem_editor,omitempty"`
	AnswerInput   *UISlotSpec `json:"answer_input,omitempty"`
	ReportViewer  *UISlotSpec `json:"report_viewer,omitempty"`
}

// All returns a map of non-nil slot names to their UISlotSpec.
func (u UISlotsManifest) All() map[string]*UISlotSpec {
	out := make(map[string]*UISlotSpec)
	if u.ProblemEditor != nil {
		out[UISlotProblemEditor] = u.ProblemEditor
	}
	if u.AnswerInput != nil {
		out[UISlotAnswerInput] = u.AnswerInput
	}
	if u.ReportViewer != nil {
		out[UISlotReportViewer] = u.ReportViewer
	}
	return out
}

// NeedsWASMForEntry reports whether any declared slot targeting entry sets needs_wasm=true.
func (u UISlotsManifest) NeedsWASMForEntry(assetPath string) bool {
	for _, spec := range u.All() {
		if spec.Entry == assetPath && spec.NeedsWASM {
			return true
		}
	}
	return false
}

// PluginManifest is the immutable declarative metadata registered on Panel for a Problem Plugin.
type PluginManifest struct {
	PluginID                   string          `json:"plugin_id"`
	Version                    string          `json:"version"`
	PluginAPIVersion           string          `json:"plugin_api_version"`
	ExecutionMode              string          `json:"execution_mode"`
	DisplayName                string          `json:"display_name,omitempty"`
	Description                string          `json:"description,omitempty"`
	BaseCapabilities           []string        `json:"base_capabilities,omitempty"`
	RequiredCapabilities       []string        `json:"required_capabilities,omitempty"`
	ProblemConfigSchema        json.RawMessage `json:"problem_config_schema"`
	AnswerPayloadSchema        json.RawMessage `json:"answer_payload_schema"`
	AnswerFilePolicy           bool            `json:"answer_file_policy,omitempty"`
	GradeReportExtensionSchema json.RawMessage `json:"grade_report_extension_schema,omitempty"`
	DefaultScoring             json.RawMessage `json:"default_scoring,omitempty"`
	UISchema                   json.RawMessage `json:"ui_schema,omitempty"`
	UISlots                    json.RawMessage `json:"ui_slots,omitempty"`
	DefaultTemplate            json.RawMessage `json:"default_template,omitempty"`
}

// ParsedUISlots parses and validates the manifest's ui_slots JSON block.
func (m PluginManifest) ParsedUISlots() (UISlotsManifest, error) {
	return parseAndValidateUISlots(m.UISlots)
}

// SupportsInlineGroupAuthoring declaratively determines whether a Problem Plugin is eligible for
// inline authoring inside a Problem Group stream:
//   - must be a first-party built-in plugin (no third-party plugin ID allowlist hardcoding),
//   - must not declare a custom sandboxed problem_editor Plugin UI Slot,
//   - must not require a Dataset Workspace (requires_dataset != true) or disable inline_authoring,
//   - must use the lightweight native form editor (widget == "" or "form").
func (m PluginManifest) SupportsInlineGroupAuthoring() bool {
	if !strings.HasPrefix(strings.TrimSpace(m.PluginID), "builtin.") {
		return false
	}
	slots, err := m.ParsedUISlots()
	if err != nil || slots.ProblemEditor != nil {
		return false
	}
	trimmed := bytes.TrimSpace(m.UISchema)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var uiSchema map[string]map[string]any
		if err := json.Unmarshal(trimmed, &uiSchema); err == nil {
			if pe, ok := uiSchema[UISlotProblemEditor]; ok && pe != nil {
				if reqDS, ok := pe["requires_dataset"].(bool); ok && reqDS {
					return false
				}
				if inlineFlag, ok := pe["inline_authoring"].(bool); ok && !inlineFlag {
					return false
				}
				if w, ok := pe["widget"].(string); ok && strings.TrimSpace(w) != "" && strings.TrimSpace(w) != "form" {
					return false
				}
			}
		}
	}
	return true
}

// EffectiveRequiredCapabilities returns the deduplicated union of base_capabilities and required_capabilities.
func (m PluginManifest) EffectiveRequiredCapabilities() []string {
	seen := make(map[string]struct{}, len(m.BaseCapabilities)+len(m.RequiredCapabilities))
	var out []string
	for _, list := range [][]string{m.BaseCapabilities, m.RequiredCapabilities} {
		for _, c := range list {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if _, ok := seen[c]; !ok {
				seen[c] = struct{}{}
				out = append(out, c)
			}
		}
	}
	return out
}

// PluginView is the JSON view returned by Panel plugin endpoints.
type PluginView struct {
	ID                           uuid.UUID       `json:"id"`
	PluginID                     string          `json:"plugin_id"`
	Version                      string          `json:"version"`
	MajorVersion                 int             `json:"major_version"`
	PluginAPIVersion             string          `json:"plugin_api_version"`
	ExecutionMode                string          `json:"execution_mode"`
	Enabled                      bool            `json:"enabled"`
	SupportsInlineGroupAuthoring bool            `json:"supports_inline_group_authoring"`
	Manifest                     json.RawMessage `json:"manifest"`
	CreatedAt                    time.Time       `json:"created_at"`
	UpdatedAt                    time.Time       `json:"updated_at"`
}

// PluginService manages Panel-side Plugin Manifest registration, enable/disable, uninstall,
// Plugin Package asset ingestion, and schema compilation (Panel NEVER executes plugin backend code).
type PluginService struct {
	pool         *pgxpool.Pool
	plugins      *store.PluginStore
	pluginAssets *store.PluginAssetStore
	blobSvc      *blobstore.Service
	auditSvc     *auth.AuditService
	clk          clock.Clock
}

func NewPluginService(pool *pgxpool.Pool, auditSvc *auth.AuditService, clk clock.Clock) *PluginService {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &PluginService{
		pool:         pool,
		plugins:      store.NewPluginStore(pool),
		pluginAssets: store.NewPluginAssetStore(pool),
		auditSvc:     auditSvc,
		clk:          clk,
	}
}

// SetBlobService attaches the central CAS BlobStore service used for Plugin Package static assets.
func (s *PluginService) SetBlobService(blobSvc *blobstore.Service) {
	s.blobSvc = blobSvc
}

// ParseAndValidateManifest validates a declarative Plugin Manifest including plugin_api_version,
// strict SemVer, execution_mode, and Draft 2020-12 JSON Schemas.
func ParseAndValidateManifest(raw []byte) (PluginManifest, semver.Version, error) {
	if len(raw) == 0 {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: manifest is required", ErrInvalidInput)
	}
	var m PluginManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: invalid manifest JSON: %v", ErrInvalidInput, err)
	}
	m.PluginID = strings.TrimSpace(m.PluginID)
	m.Version = strings.TrimSpace(m.Version)
	m.PluginAPIVersion = strings.TrimSpace(m.PluginAPIVersion)
	m.ExecutionMode = strings.TrimSpace(m.ExecutionMode)

	if !pluginIDPattern.MatchString(m.PluginID) {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: invalid plugin_id %q", ErrInvalidInput, m.PluginID)
	}
	ver, err := semver.Parse(m.Version)
	if err != nil {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if m.PluginAPIVersion != "v1" {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: unsupported plugin_api_version %q (must be \"v1\")", ErrInvalidInput, m.PluginAPIVersion)
	}
	if m.ExecutionMode != store.ExecutionModeSingleShot && m.ExecutionMode != store.ExecutionModeStagedDAG {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: invalid execution_mode %q (must be single_shot or staged_dag)", ErrInvalidInput, m.ExecutionMode)
	}

	if _, err := jsonschema.CompileDraft202012(m.ProblemConfigSchema); err != nil {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: problem_config_schema: %v", ErrInvalidInput, err)
	}
	if _, err := jsonschema.CompileDraft202012(m.AnswerPayloadSchema); err != nil {
		return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: answer_payload_schema: %v", ErrInvalidInput, err)
	}
	if len(m.GradeReportExtensionSchema) > 0 && string(bytes.TrimSpace(m.GradeReportExtensionSchema)) != "null" {
		if _, err := jsonschema.CompileDraft202012(m.GradeReportExtensionSchema); err != nil {
			return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: grade_report_extension_schema: %v", ErrInvalidInput, err)
		}
	}
	if err := validateUISchema(m.UISchema); err != nil {
		return PluginManifest{}, semver.Version{}, err
	}
	if len(bytes.TrimSpace(m.UISchema)) == 0 || bytes.Equal(bytes.TrimSpace(m.UISchema), []byte("null")) {
		m.UISchema = nil
	}
	if _, err := parseAndValidateUISlots(m.UISlots); err != nil {
		return PluginManifest{}, semver.Version{}, err
	}
	if len(bytes.TrimSpace(m.UISlots)) == 0 || bytes.Equal(bytes.TrimSpace(m.UISlots), []byte("null")) {
		m.UISlots = nil
	}
	return m, ver, nil
}

func validateUISchema(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return fmt.Errorf("%w: ui_schema must be a JSON object", ErrInvalidInput)
	}
	for slotKey, slotVal := range obj {
		slotTrimmed := bytes.TrimSpace(slotVal)
		if len(slotTrimmed) == 0 || bytes.Equal(slotTrimmed, []byte("null")) {
			continue
		}
		var slotObj map[string]any
		if err := json.Unmarshal(slotTrimmed, &slotObj); err != nil || slotObj == nil {
			return fmt.Errorf("%w: ui_schema.%s must be a JSON object", ErrInvalidInput, slotKey)
		}
		if slotKey == UISlotAnswerInput {
			if wl, ok := slotObj["workspace_layout"]; ok {
				wlStr, isStr := wl.(string)
				if !isStr || (wlStr != "split" && wlStr != "inline_sheet") {
					return fmt.Errorf("%w: ui_schema.answer_input.workspace_layout must be \"split\" or \"inline_sheet\"", ErrInvalidInput)
				}
			}
		}
	}
	return nil
}

func parseAndValidateUISlots(raw json.RawMessage) (UISlotsManifest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return UISlotsManifest{}, nil
	}
	var slots UISlotsManifest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&slots); err != nil {
		return UISlotsManifest{}, fmt.Errorf("%w: invalid ui_slots: %v", ErrInvalidInput, err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return UISlotsManifest{}, fmt.Errorf("%w: invalid ui_slots: trailing data", ErrInvalidInput)
	}

	validateSlot := func(name string, spec *UISlotSpec) error {
		if spec == nil {
			return nil
		}
		cleanEntry, err := blobstore.ValidateRelativePath(spec.Entry)
		if err != nil {
			return fmt.Errorf("%w: ui_slots.%s.entry %q is invalid: %v", ErrInvalidInput, name, spec.Entry, err)
		}
		spec.Entry = cleanEntry
		if spec.Mode != "" && spec.Mode != UISlotModeAugment && spec.Mode != UISlotModeReplace {
			return fmt.Errorf("%w: ui_slots.%s.mode %q must be %q or %q", ErrInvalidInput, name, spec.Mode, UISlotModeAugment, UISlotModeReplace)
		}
		return nil
	}
	if err := validateSlot(UISlotProblemEditor, slots.ProblemEditor); err != nil {
		return UISlotsManifest{}, err
	}
	if err := validateSlot(UISlotAnswerInput, slots.AnswerInput); err != nil {
		return UISlotsManifest{}, err
	}
	if err := validateSlot(UISlotReportViewer, slots.ReportViewer); err != nil {
		return UISlotsManifest{}, err
	}
	return slots, nil
}

// Register persists an immutable Plugin Manifest on Panel (Admin only) and records plugin.registered in Audit Log.
func (s *PluginService) Register(ctx context.Context, actor *auth.Principal, rawManifest []byte, enabled bool, ip string) (PluginView, error) {
	manifest, ver, err := ParseAndValidateManifest(rawManifest)
	if err != nil {
		return PluginView{}, err
	}

	canonicalJSON, err := json.Marshal(manifest)
	if err != nil {
		return PluginView{}, fmt.Errorf("marshal canonical plugin manifest: %w", err)
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	rec := store.Plugin{
		ID:               uuidv7.NewAt(now),
		PluginID:         manifest.PluginID,
		Version:          ver.String(),
		MajorVersion:     ver.Major,
		PluginAPIVersion: manifest.PluginAPIVersion,
		ExecutionMode:    manifest.ExecutionMode,
		ManifestJSON:     canonicalJSON,
		Enabled:          enabled,
		CreatedBy:        actorID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.plugins.CreateTx(ctx, tx, rec); err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionPluginRegistered,
			TargetType:  "plugin",
			TargetID:    rec.PluginID + "@" + rec.Version,
			Metadata: map[string]any{
				"plugin_id":          rec.PluginID,
				"version":            rec.Version,
				"plugin_api_version": rec.PluginAPIVersion,
				"execution_mode":     rec.ExecutionMode,
				"enabled":            rec.Enabled,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return PluginView{}, ErrConflict
		}
		return PluginView{}, err
	}
	return toPluginView(rec), nil
}

// List returns Plugin Manifests: Admin sees all (or filtered); Instructor sees ONLY enabled plugins (read-only).
func (s *PluginService) List(ctx context.Context, actor *auth.Principal, onlyEnabled bool) ([]PluginView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	if actor.User.GlobalRole != rbac.RoleAdmin {
		onlyEnabled = true
	}
	items, err := s.plugins.List(ctx, onlyEnabled)
	if err != nil {
		return nil, err
	}
	out := make([]PluginView, 0, len(items))
	for _, it := range items {
		if onlyEnabled && !builtinmanifests.AvailableForAuthoring(it.PluginID) {
			continue
		}
		out = append(out, toPluginView(it))
	}
	return out, nil
}

// GetByIDVersion loads a registered Plugin record and parsed manifest.
func (s *PluginService) GetByIDVersion(ctx context.Context, pluginID, version string) (store.Plugin, PluginManifest, error) {
	return decodeStoredPlugin(s.plugins.GetByIDVersion(ctx, strings.TrimSpace(pluginID), strings.TrimSpace(version)))
}

func decodeStoredPlugin(rec store.Plugin, err error) (store.Plugin, PluginManifest, error) {
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Plugin{}, PluginManifest{}, ErrNotFound
		}
		return store.Plugin{}, PluginManifest{}, err
	}
	var m PluginManifest
	if err := json.Unmarshal(rec.ManifestJSON, &m); err != nil {
		return store.Plugin{}, PluginManifest{}, fmt.Errorf("unmarshal stored plugin manifest: %w", err)
	}
	return rec, m, nil
}

// SetEnabled enables or disables a registered Plugin Manifest (Admin only) and records Audit Log.
func (s *PluginService) SetEnabled(ctx context.Context, actor *auth.Principal, pluginID, version string, enabled bool, ip string) (PluginView, error) {
	pluginID = strings.TrimSpace(pluginID)
	version = strings.TrimSpace(version)
	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	var updated store.Plugin
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		updated, err = s.plugins.SetEnabledTx(ctx, tx, pluginID, version, enabled, now)
		if err != nil {
			return err
		}
		action := auth.AuditActionPluginDisabled
		if enabled {
			action = auth.AuditActionPluginEnabled
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      action,
			TargetType:  "plugin",
			TargetID:    pluginID + "@" + version,
			Metadata: map[string]any{
				"plugin_id": pluginID,
				"version":   version,
				"enabled":   enabled,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PluginView{}, ErrNotFound
		}
		return PluginView{}, err
	}
	return toPluginView(updated), nil
}

// Uninstall removes an unreferenced Plugin Manifest (Admin only) and records plugin.uninstalled in Audit Log.
func (s *PluginService) Uninstall(ctx context.Context, actor *auth.Principal, pluginID, version, ip string) error {
	pluginID = strings.TrimSpace(pluginID)
	version = strings.TrimSpace(version)
	actorID, actorType := auth.ActorFromPrincipal(actor)

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.plugins.GetByIDVersionTx(ctx, tx, pluginID, version); err != nil {
			return err
		}
		referenced, err := s.plugins.IsReferencedTx(ctx, tx, pluginID, version)
		if err != nil {
			return err
		}
		if referenced {
			return ErrPluginInUse
		}
		deletedAssets, err := s.pluginAssets.DeleteByPluginTx(ctx, tx, pluginID, version)
		if err != nil {
			return err
		}
		if s.blobSvc != nil {
			if _, err := s.blobSvc.DeleteReferencesByOwnerTx(ctx, tx, store.BlobOwnerPluginAsset, pluginID+"@"+version); err != nil {
				return err
			}
		} else if deletedAssets > 0 {
			return errors.New("blob service unavailable while uninstalling plugin with static assets")
		}
		if _, err := s.plugins.DeleteTx(ctx, tx, pluginID, version); err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionPluginUninstalled,
			TargetType:  "plugin",
			TargetID:    pluginID + "@" + version,
			Metadata: map[string]any{
				"plugin_id": pluginID,
				"version":   version,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func toPluginView(p store.Plugin) PluginView {
	var manifest PluginManifest
	_ = json.Unmarshal(p.ManifestJSON, &manifest)
	if manifest.PluginID == "" {
		manifest.PluginID = p.PluginID
	}
	return PluginView{
		ID:                           p.ID,
		PluginID:                     p.PluginID,
		Version:                      p.Version,
		MajorVersion:                 p.MajorVersion,
		PluginAPIVersion:             p.PluginAPIVersion,
		ExecutionMode:                p.ExecutionMode,
		Enabled:                      p.Enabled,
		SupportsInlineGroupAuthoring: manifest.SupportsInlineGroupAuthoring(),
		Manifest:                     json.RawMessage(p.ManifestJSON),
		CreatedAt:                    p.CreatedAt,
		UpdatedAt:                    p.UpdatedAt,
	}
}
