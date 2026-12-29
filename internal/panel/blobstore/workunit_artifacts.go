package blobstore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/uuidv7"
)

// SubmissionAttachmentClaim describes a single user-uploaded attachment referenced by an Answer Payload.
type SubmissionAttachmentClaim struct {
	MemberID    string
	InlineImage bool
	Scope       string
	SHA256      string
	SizeBytes   int64
}

// BindSubmissionAttachmentsTx validates total attachment quota, locks each distinct digest in
// deterministic order under FOR UPDATE (strict mutual exclusion with GC Phase 1), verifies the
// submitting user holds a live upload of the declared size, and inserts permanent
// submission_attachment references inside tx.
func (s *Service) BindSubmissionAttachmentsTx(
	ctx context.Context,
	tx pgx.Tx,
	userID uuid.UUID,
	submissionID uuid.UUID,
	attachments []SubmissionAttachmentClaim,
	now time.Time,
) error {
	if len(attachments) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.clk.Now().UTC()
	}

	files := 0
	remaining := s.quotas.MaxSubmissionTotal
	digests := make(map[string]SubmissionAttachmentClaim, len(attachments))
	keys := make([]string, 0, len(attachments))
	// Lock bytes once, but retain a separate authorization for every member.
	members := make(map[string]map[string]struct{})
	for _, att := range attachments {
		if !att.InlineImage {
			files++
			if files > s.quotas.MaxSubmissionAttachments {
				return fmt.Errorf("%w: too many attachments", ErrInvalidSubmissionAttachment)
			}
		}
		if att.SizeBytes < 0 || att.SizeBytes > s.quotas.MaxSubmissionAttachment || att.SizeBytes > remaining {
			return fmt.Errorf("%w: submission attachments exceed the total size limit", ErrInvalidSubmissionAttachment)
		}
		remaining -= att.SizeBytes

		norm, err := NormalizeSHA256(att.SHA256)
		if err != nil {
			return fmt.Errorf("%w: invalid attachment digest", ErrInvalidSubmissionAttachment)
		}
		if members[norm] == nil {
			members[norm] = make(map[string]struct{})
		}
		members[norm][att.MemberID] = struct{}{}
		if claim, exists := digests[norm]; exists {
			// Different references may point to identical bytes. Check each
			// additional scope, but take only one CAS lock per digest.
			if claim.Scope != att.Scope {
				owned, err := s.dbStore.HasLiveUpload(ctx, tx, userID.String(), norm, now, &att.Scope)
				if err != nil {
					return err
				}
				if !owned {
					return ErrInvalidSubmissionAttachment
				}
			}
			if claim.SizeBytes != att.SizeBytes {
				return fmt.Errorf("%w: conflicting attachment sizes", ErrInvalidSubmissionAttachment)
			}
			continue
		}
		keys = append(keys, norm)
		digests[norm] = att
	}

	// Lock distinct digests in deterministic order across concurrent submissions to prevent deadlocks.
	sort.Strings(keys)
	userOwner := userID.String()
	subOwner := submissionID.String()
	for _, digest := range keys {
		obj, err := s.dbStore.LockObjectForUpdateTx(ctx, tx, digest)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: attachment is not a live upload by this user", ErrInvalidSubmissionAttachment)
		}
		if err != nil {
			return err
		}
		if obj.Status == store.BlobStatusDeleting {
			return ErrBlobDeleting
		}
		claim := digests[digest]
		owned, err := s.dbStore.HasLiveUpload(ctx, tx, userOwner, digest, now, &claim.Scope)
		if err != nil {
			return err
		}
		if !owned || obj.SizeBytes != claim.SizeBytes {
			return fmt.Errorf("%w: attachment is not a live upload of the declared size by this user", ErrInvalidSubmissionAttachment)
		}
		for member := range members[digest] {
			if err := s.dbStore.InsertReferenceTx(ctx, tx, store.BlobReference{
				UploadScope: member,
				ID:          uuidv7.NewAt(now),
				BlobSHA256:  digest,
				OwnerType:   store.BlobOwnerSubmissionAttachment,
				OwnerID:     subOwner,
				Visibility:  store.BlobVisibilityPublic,
				CreatedAt:   now,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// WorkUnitArtifactRequest carries the declared exported artifacts, named outputs, and optional
// Grade Report to verify against the completing Work Unit's lease uploads and evaluation quotas.
type WorkUnitArtifactRequest struct {
	EvaluationID                          uuid.UUID
	LeaseID                               uuid.UUID
	Exported                              []gradereport.ArtifactRefReport
	NamedOutputs                          map[string]gradereport.ArtifactRefReport
	Report                                *gradereport.GradeReport
	AllowPriorEvaluationReportAttachments bool
	Now                                   time.Time
}

type artifactExportKey struct {
	purpose string
	digest  string
}

type artifactPublication struct {
	digest     string
	size       int64
	purpose    string
	visibility string
	mediaType  string
	existing   bool
}

// PreparedWorkUnitArtifacts holds validated, quota-checked Work Unit artifact publications
// ready to be committed atomically via CommitWorkUnitArtifactsTx.
type PreparedWorkUnitArtifacts struct {
	EvaluationID uuid.UUID
	NamedOutputs map[string]gradereport.ArtifactRefReport
	publications map[artifactExportKey]artifactPublication
}

// PrepareWorkUnitArtifactsTx validates lease upload ownership, per-purpose size caps, and
// cumulative per-Evaluation intermediate quotas (1 GiB default). When req.Report is non-nil,
// it also validates and canonicalizes req.Report.Artifacts against either this lease's exports
// or (when AllowPriorEvaluationReportAttachments is true, e.g. Aggregate) upstream
// report_attachments already registered for the Evaluation.
func (s *Service) PrepareWorkUnitArtifactsTx(
	ctx context.Context,
	tx pgx.Tx,
	req WorkUnitArtifactRequest,
) (*PreparedWorkUnitArtifacts, error) {
	if len(req.Exported) == 0 && len(req.NamedOutputs) == 0 && (req.Report == nil || len(req.Report.Artifacts) == 0) {
		return &PreparedWorkUnitArtifacts{EvaluationID: req.EvaluationID}, nil
	}
	now := req.Now
	if now.IsZero() {
		now = s.clk.Now().UTC()
	}

	quotas := s.quotas
	exports := make(map[artifactExportKey]artifactPublication, len(req.Exported)+len(req.NamedOutputs))

	validateOne := func(art gradereport.ArtifactRefReport) (artifactPublication, error) {
		digest, err := NormalizeSHA256(art.SHA256)
		if err != nil || art.SizeBytes < 0 {
			return artifactPublication{}, fmt.Errorf("%w: invalid digest or size", ErrInvalidArtifact)
		}
		var (
			purpose    string
			sizeCap    int64
			visibility string
		)
		switch art.Purpose {
		case store.BlobOwnerReportAttachment:
			purpose = store.BlobOwnerReportAttachment
			sizeCap = quotas.MaxReportAttachment
			visibility = gradereport.NormalizeVisibility(art.Visibility)
			if visibility == "" {
				return artifactPublication{}, fmt.Errorf("%w: invalid visibility for report_attachment", ErrInvalidArtifact)
			}
		case store.BlobOwnerIntermediateArtifact:
			purpose = store.BlobOwnerIntermediateArtifact
			sizeCap = quotas.MaxIntermediateArtifact
			visibility = store.BlobVisibilityHidden
		default:
			return artifactPublication{}, fmt.Errorf("%w: unsupported artifact purpose %q", ErrInvalidArtifact, art.Purpose)
		}

		key := artifactExportKey{purpose: purpose, digest: digest}
		if prior, ok := exports[key]; ok {
			if prior.size != art.SizeBytes || prior.visibility != visibility {
				return artifactPublication{}, fmt.Errorf("%w: inconsistent declarations for one digest", ErrInvalidArtifact)
			}
			return prior, nil
		}

		obj, err := s.dbStore.GetLeaseArtifactTx(ctx, tx, req.LeaseID.String(), digest, now)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (obj.Status != store.BlobStatusActive || obj.SizeBytes != art.SizeBytes)) {
			return artifactPublication{}, fmt.Errorf("%w: no matching upload from the completing lease", ErrInvalidArtifact)
		}
		if err != nil {
			return artifactPublication{}, err
		}
		if sizeCap > 0 && obj.SizeBytes > sizeCap {
			return artifactPublication{}, fmt.Errorf("%w: %s size %d exceeds limit %d", ErrInvalidArtifact, purpose, obj.SizeBytes, sizeCap)
		}
		pub := artifactPublication{
			digest:     digest,
			size:       obj.SizeBytes,
			purpose:    purpose,
			visibility: visibility,
			mediaType:  obj.MediaType,
		}
		exports[key] = pub
		return pub, nil
	}

	for _, art := range req.Exported {
		if _, err := validateOne(art); err != nil {
			return nil, err
		}
	}

	var canonicalNamed map[string]gradereport.ArtifactRefReport
	if len(req.NamedOutputs) > 0 {
		canonicalNamed = make(map[string]gradereport.ArtifactRefReport, len(req.NamedOutputs))
		for _, slot := range slices.Sorted(maps.Keys(req.NamedOutputs)) {
			if strings.TrimSpace(slot) == "" {
				return nil, fmt.Errorf("%w: empty named_output slot", ErrInvalidArtifact)
			}
			ref := req.NamedOutputs[slot]
			pub, err := validateOne(ref)
			if err != nil {
				return nil, err
			}
			ref.SHA256 = pub.digest
			ref.SizeBytes = pub.size
			ref.Purpose = pub.purpose
			ref.Visibility = pub.visibility
			ref.MediaType = pub.mediaType
			canonicalNamed[slot] = ref
		}
	}

	// Enforce cumulative per-Evaluation intermediate artifact cap (1 GiB default).
	hasIntermediate := false
	for k := range exports {
		if k.purpose == store.BlobOwnerIntermediateArtifact {
			hasIntermediate = true
			break
		}
	}
	if hasIntermediate {
		existingMap, err := s.dbStore.ListIntermediateArtifactSizesTx(ctx, tx, req.EvaluationID.String())
		if err != nil {
			return nil, err
		}
		var totalBytes int64
		for _, sz := range existingMap {
			totalBytes += sz
		}
		for key, pub := range exports {
			if key.purpose != store.BlobOwnerIntermediateArtifact {
				continue
			}
			if _, exists := existingMap[pub.digest]; exists {
				pub.existing = true
				exports[key] = pub
				continue
			}
			totalBytes += pub.size
		}
		if quotas.MaxEvaluationIntermediateTotal > 0 && totalBytes > quotas.MaxEvaluationIntermediateTotal {
			return nil, fmt.Errorf("%w: evaluation intermediate artifacts total %d exceeds limit %d", ErrInvalidArtifact, totalBytes, quotas.MaxEvaluationIntermediateTotal)
		}
	}

	if req.Report != nil {
		for i := range req.Report.Artifacts {
			ref := &req.Report.Artifacts[i]
			digest, err := NormalizeSHA256(ref.SHA256)
			vis := gradereport.NormalizeVisibility(ref.Visibility)
			if err != nil || vis == "" {
				return nil, fmt.Errorf("%w: report artifact has invalid digest or visibility", ErrInvalidArtifact)
			}
			if published, ok := exports[artifactExportKey{purpose: store.BlobOwnerReportAttachment, digest: digest}]; ok {
				if published.size != ref.SizeBytes || published.visibility != vis {
					return nil, fmt.Errorf("%w: report artifact does not match its export", ErrInvalidArtifact)
				}
				ref.SHA256, ref.Visibility, ref.MediaType, ref.Purpose = digest, published.visibility, published.mediaType, store.BlobOwnerReportAttachment
				continue
			}
			if req.AllowPriorEvaluationReportAttachments {
				obj, err := s.dbStore.GetEvaluationReportAttachmentTx(ctx, tx, req.EvaluationID.String(), digest, vis)
				if err == nil && obj.SizeBytes == ref.SizeBytes {
					ref.SHA256, ref.Visibility, ref.MediaType, ref.Purpose = digest, vis, obj.MediaType, store.BlobOwnerReportAttachment
					continue
				}
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, err
				}
			}
			return nil, fmt.Errorf("%w: report artifact does not match its export", ErrInvalidArtifact)
		}
	}

	return &PreparedWorkUnitArtifacts{
		EvaluationID: req.EvaluationID,
		NamedOutputs: canonicalNamed,
		publications: exports,
	}, nil
}

// CommitWorkUnitArtifactsTx atomically registers every new prepared artifact reference inside a
// nested SQL savepoint under FOR UPDATE GC exclusion. If any blob is missing or marked deleting,
// the savepoint rolls back and returns ErrInvalidArtifact without aborting the outer transaction.
func (s *Service) CommitWorkUnitArtifactsTx(ctx context.Context, tx pgx.Tx, prepared *PreparedWorkUnitArtifacts) error {
	if prepared == nil || len(prepared.publications) == 0 {
		return nil
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer nested.Rollback(ctx)

	keys := slices.SortedFunc(maps.Keys(prepared.publications), func(a, b artifactExportKey) int {
		if a.purpose != b.purpose {
			return strings.Compare(a.purpose, b.purpose)
		}
		return strings.Compare(a.digest, b.digest)
	})
	ownerID := prepared.EvaluationID.String()
	for _, key := range keys {
		pub := prepared.publications[key]
		if pub.existing {
			continue
		}
		// Both report_attachment and in-flight intermediate_artifact start with expires_at = NULL.
		// When the Evaluation enters any terminal state, ExpireEvaluationIntermediatesTx stamps
		// expires_at = finished_at + 24h on all intermediate_artifact references of evaluationID.
		_, err := s.RegisterReferenceTx(ctx, nested, ReferenceSpec{
			BlobSHA256: pub.digest,
			OwnerType:  pub.purpose,
			OwnerID:    ownerID,
			Visibility: pub.visibility,
			Permanent:  true,
		})
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrBlobDeleting) {
			return fmt.Errorf("%w: %v", ErrInvalidArtifact, err)
		}
		if err != nil {
			return err
		}
	}
	return nested.Commit(ctx)
}

// PublishWorkUnitArtifactsTx prepares and immediately commits a Work Unit's exported artifacts
// and named outputs inside tx.
func (s *Service) PublishWorkUnitArtifactsTx(
	ctx context.Context,
	tx pgx.Tx,
	req WorkUnitArtifactRequest,
) (map[string]gradereport.ArtifactRefReport, error) {
	prepared, err := s.PrepareWorkUnitArtifactsTx(ctx, tx, req)
	if err != nil {
		return nil, err
	}
	if err := s.CommitWorkUnitArtifactsTx(ctx, tx, prepared); err != nil {
		return nil, err
	}
	return prepared.NamedOutputs, nil
}
