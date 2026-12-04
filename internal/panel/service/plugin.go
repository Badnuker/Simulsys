package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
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
	GradeReportExtensionSchema json.RawMessage `json:"grade_report_extension_schema,omitempty"`
	DefaultScoring             json.RawMessage `json:"default_scoring,omitempty"`
	UISlots                    json.RawMessage `json:"ui_slots,omitempty"`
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
	ID               uuid.UUID       `json:"id"`
	PluginID         string          `json:"plugin_id"`
	Version          string          `json:"version"`
	MajorVersion     int             `json:"major_version"`
	PluginAPIVersion string          `json:"plugin_api_version"`
	ExecutionMode    string          `json:"execution_mode"`
	Enabled          bool            `json:"enabled"`
	Manifest         json.RawMessage `json:"manifest"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// PluginService manages Panel-side Plugin Manifest registration, enable/disable, uninstall,
// and schema compilation (Panel NEVER executes plugin backend code).
type PluginService struct {
	pool     *pgxpool.Pool
	plugins  *store.PluginStore
	auditSvc *auth.AuditService
	clk      clock.Clock
}

func NewPluginService(pool *pgxpool.Pool, auditSvc *auth.AuditService, clk clock.Clock) *PluginService {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &PluginService{
		pool:     pool,
		plugins:  store.NewPluginStore(pool),
		auditSvc: auditSvc,
		clk:      clk,
	}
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
	if len(m.GradeReportExtensionSchema) > 0 && string(m.GradeReportExtensionSchema) != "null" {
		if _, err := jsonschema.CompileDraft202012(m.GradeReportExtensionSchema); err != nil {
			return PluginManifest{}, semver.Version{}, fmt.Errorf("%w: grade_report_extension_schema: %v", ErrInvalidInput, err)
		}
	}
	return m, ver, nil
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
		if s.auditSvc != nil {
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
		}
		return nil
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
		if s.auditSvc != nil {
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
		}
		return nil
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
		if _, err := s.plugins.DeleteTx(ctx, tx, pluginID, version); err != nil {
			return err
		}
		if s.auditSvc != nil {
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
		}
		return nil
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
	return PluginView{
		ID:               p.ID,
		PluginID:         p.PluginID,
		Version:          p.Version,
		MajorVersion:     p.MajorVersion,
		PluginAPIVersion: p.PluginAPIVersion,
		ExecutionMode:    p.ExecutionMode,
		Enabled:          p.Enabled,
		Manifest:         json.RawMessage(p.ManifestJSON),
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}
}
