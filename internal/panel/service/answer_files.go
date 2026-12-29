package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/answerfiles"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

// AnswerFileLimits exposes current submission quotas separately from the frozen problem configuration.
func AnswerFileLimits(q blobstore.Quotas) answerfiles.Limits {
	return answerfiles.Limits{Count: q.MaxSubmissionAttachments, FileBytes: q.MaxSubmissionAttachment, TotalBytes: q.MaxSubmissionTotal}
}

func checkFileLimits(raw []byte, q blobstore.Quotas) error {
	var rules answerfiles.Rules
	platform := AnswerFileLimits(q)
	if err := json.Unmarshal(raw, &rules); err != nil {
		return err
	}
	if field := rules.InvalidField(&platform); field != "" {
		const message = "Use positive integer file limits within platform quotas and valid file types and answer requirements."
		return &ProblemConfigInvalidError{Message: message, Diagnostics: []ValidationDiagnosticView{{Path: field, Code: "INVALID_ANSWER_FILE_LIMIT", Message: message, Severity: "error"}}}
	}
	return nil
}

func (s *SubmissionService) practiceRevision(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, revisionID *uuid.UUID) (store.ProblemRevision, error) {
	var empty store.ProblemRevision
	prob, err := s.problems.GetProblem(ctx, problemID)
	if errors.Is(err, store.ErrNotFound) {
		return empty, ErrNotFound
	}
	if err != nil {
		return empty, err
	}
	author, err := s.isAdminOrProblemMaintainer(ctx, actor, problemID)
	if err != nil {
		return empty, err
	}
	if !author && (prob.Visibility != store.ProblemVisibilityPublic || prob.VisibilityScope != store.ProblemVisibilityScopeLibrary) {
		return empty, ErrForbidden
	}
	if revisionID == nil {
		revisionID = prob.LatestRevisionID
	}
	if revisionID == nil {
		return empty, fmt.Errorf("%w: problem has no published revision", ErrInvalidInput)
	}
	rev, err := s.problems.GetRevision(ctx, *revisionID)
	if errors.Is(err, store.ErrNotFound) {
		return empty, ErrNotFound
	}
	if err != nil {
		return empty, err
	}
	if rev.ProblemID != problemID {
		return empty, ErrNotFound
	}
	if !author && rev.ArchivedAt != nil {
		return empty, fmt.Errorf("%w: target problem revision is archived", ErrInvalidInput)
	}
	return rev, nil
}

// A user can submit the same upload again on this paper, but not move a CAS
// reference between practice, assessment items, or attempts.
func uploadScope(sub store.Submission) string {
	scope := sub.ProblemRevisionID.String()
	if sub.AssessmentID != nil {
		scope += "/" + sub.AssessmentID.String() + "/" + sub.AssessmentItemID.String() + "/" + sub.AssessmentAttemptID.String()
	}
	return scope
}

type UploadTarget struct {
	AssessmentID, ItemID  uuid.UUID
	ProblemID, RevisionID uuid.UUID
	Name                  string
	Attached              []string
}

type UploadAllowance struct {
	Scope    string
	MaxBytes int64
}

func (s *SubmissionService) AuthorizeAttachment(ctx context.Context, actor *auth.Principal, target UploadTarget) (UploadAllowance, error) {
	var limit UploadAllowance
	if actor == nil || !actor.AllowsScope(rbac.ScopeSubmissionsWrite) {
		return limit, ErrForbidden
	}
	sub := store.Submission{UserID: actor.User.ID, CreatedAt: s.clk.Now().UTC()}
	var rev store.ProblemRevision
	if target.AssessmentID == uuid.Nil {
		var err error
		rev, err = s.practiceRevision(ctx, actor, target.ProblemID, &target.RevisionID)
		if err != nil {
			return limit, err
		}
	}
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if target.AssessmentID != uuid.Nil {
			if actor.User.GlobalRole != rbac.RoleStudent {
				return ErrForbidden
			}
			a := s.assessments
			assessment, item, attempt, policy, err := a.submissionContext(ctx, tx, actor, target.AssessmentID, target.ItemID)
			if err != nil {
				return err
			}
			if _, _, err := a.checkSubmissionPolicy(ctx, tx, assessment, item, attempt, policy, sub.CreatedAt); err != nil {
				return err
			}
			sub.AssessmentID, sub.AssessmentItemID, sub.AssessmentAttemptID = &assessment.ID, &item.ID, &attempt.ID
			rev, err = s.problems.GetRevisionTx(ctx, tx, item.PinnedRevisionID)
			if err != nil {
				return err
			}
		}
		limit.MaxBytes = s.blobs.Quotas().MaxSubmissionAttachment
		if rev.ProblemKind == store.ProblemKindGroup {
			return nil
		}
		plugin, manifest, err := decodeStoredPlugin(s.pluginSvc.plugins.GetForSubmissionTx(ctx, tx, rev.PluginID, rev.PluginVersion))
		if err != nil {
			return err
		}
		if !plugin.Enabled {
			return ErrForbidden
		}
		if !manifest.AnswerFilePolicy {
			return nil
		}
		sub.ProblemRevisionID = rev.ID
		limit.Scope = uploadScope(sub)
		var rules answerfiles.Rules
		if err := json.Unmarshal(rev.ProblemConfigJSON, &rules); err != nil {
			return err
		}
		if !rules.Allows(target.Name) {
			return fmt.Errorf("%w: attachment name or type not allowed", ErrInvalidInput)
		}
		limits := rules.Effective(AnswerFileLimits(s.blobs.Quotas()))
		if len(target.Attached) >= limits.Count {
			return fmt.Errorf("%w: too many attachments", ErrInvalidInput)
		}
		used, err := checkUploads(ctx, tx, sub, rules, limits, target.Attached, nil)
		if err != nil {
			return err
		}
		limit.MaxBytes = min(limits.FileBytes, limits.TotalBytes-used)
		if limit.MaxBytes <= 0 {
			return blobstore.ErrQuotaExceeded
		}
		return nil
	})
	return limit, assessmentError(err)
}

func (s *SubmissionService) checkAnswerFiles(ctx context.Context, tx pgx.Tx, sub store.Submission, rev store.ProblemRevision, payload AnswerPayload) error {
	var rules answerfiles.Rules
	if err := json.Unmarshal(rev.ProblemConfigJSON, &rules); err != nil {
		return err
	}
	limits := rules.Effective(AnswerFileLimits(s.blobs.Quotas()))
	if len(payload.Attachments) > limits.Count {
		return fmt.Errorf("%w: too many attachments", ErrInvalidInput)
	}
	ids := make([]string, len(payload.Attachments))
	for i, a := range payload.Attachments {
		ids[i] = a.ReferenceID
	}
	_, err := checkUploads(ctx, tx, sub, rules, limits, ids, payload.Attachments)
	return err
}

func checkUploads(ctx context.Context, tx pgx.Tx, sub store.Submission, rules answerfiles.Rules, limits answerfiles.Limits, refs []string, claims []AnswerAttachment) (int64, error) {
	if len(refs) == 0 {
		return 0, nil
	}
	ids := make([]uuid.UUID, len(refs))
	for i, ref := range refs {
		id, err := uuid.Parse(ref)
		if err != nil {
			return 0, fmt.Errorf("%w: invalid attachment reference", ErrInvalidInput)
		}
		ids[i] = id
	}
	uploads, err := store.AnswerUploads(ctx, tx, sub.UserID, uploadScope(sub), ids, sub.CreatedAt)
	if err != nil {
		return 0, err
	}
	if len(uploads) != len(ids) {
		return 0, fmt.Errorf("%w: duplicate or unavailable attachment", ErrInvalidInput)
	}
	var total int64
	for _, file := range uploads {
		if !rules.Allows(file.Name) {
			return 0, fmt.Errorf("%w: attachment type not allowed", ErrInvalidInput)
		}
		if file.Size > limits.FileBytes || file.Size > limits.TotalBytes-total {
			return 0, fmt.Errorf("%w: attachment size exceeds quota", ErrInvalidInput)
		}
		total += file.Size
		if claims != nil {
			for i, id := range ids {
				if id == file.ID {
					a := claims[i]
					if a.SHA256 != file.SHA256 || a.Name != file.Name || a.SizeBytes != file.Size || a.Kind != "" && a.Kind != "blob" {
						return 0, fmt.Errorf("%w: attachment metadata does not match upload", ErrInvalidInput)
					}
				}
			}
		}
	}
	return total, nil
}
