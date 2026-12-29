package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/jsonschema"
)

const problemImagePrefix = "problem-image:"

var imageMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()

// Only Markdown image nodes are references. A digest in ordinary text, code,
// a link, or an unrelated configuration value grants no access to its bytes.
type problemImages map[string]string

func (refs problemImages) add(source, visibility string) error {
	if !strings.Contains(source, problemImagePrefix) {
		return nil
	}
	root := imageMarkdown.Parse(text.NewReader([]byte(source)))
	return ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		img, ok := node.(*ast.Image)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}
		raw, managed := strings.CutPrefix(string(img.Destination), problemImagePrefix)
		if !managed {
			return ast.WalkContinue, nil
		}
		digest, err := blobstore.NormalizeSHA256(raw)
		if err != nil || digest != raw {
			return ast.WalkStop, fmt.Errorf("%w: invalid problem image", ErrInvalidInput)
		}
		if refs[digest] != store.BlobVisibilityPublic {
			refs[digest] = visibility
		}
		return ast.WalkContinue, nil
	})
}

// Read just Markdown fields, not the rules themselves. Partial draft values
// remain editable; only active fields can contribute to a frozen revision.
func collectProblemImages(stem string, config []byte, draft bool) (problemImages, error) {
	refs := problemImages{}
	if err := refs.add(stem, store.BlobVisibilityPublic); err != nil {
		return nil, err
	}
	if !bytes.Contains(config, []byte("problem-image")) && !bytes.Contains(config, []byte(`\u`)) {
		return refs, nil
	}
	var fields struct {
		Mode         string `json:"answer_mode"`
		Instructions string `json:"answer_instructions_md"`
		Template     string `json:"answer_template_md"`
		Grading      struct {
			Mode      string `json:"mode"`
			Reference string `json:"reference_answer_md"`
			Notes     string `json:"grading_notes_md"`
			Rubric    []struct {
				Notes         string `json:"grading_notes_md"`
				LevelsEnabled bool   `json:"levels_enabled"`
				Levels        []struct {
					Criteria string `json:"criteria_md"`
				} `json:"levels"`
			} `json:"rubric"`
		} `json:"manual_grading"`
	}
	if err := json.Unmarshal(config, &fields); err != nil {
		return nil, fmt.Errorf("%w: invalid problem image field", ErrInvalidInput)
	}
	if err := refs.add(fields.Instructions, store.BlobVisibilityPublic); err != nil {
		return nil, err
	}
	if draft || fields.Mode == "online" || fields.Mode == "mixed" {
		if err := refs.add(fields.Template, store.BlobVisibilityPublic); err != nil {
			return nil, err
		}
	}
	if err := refs.add(fields.Grading.Reference, store.BlobVisibilityHidden); err != nil {
		return nil, err
	}
	if err := refs.add(fields.Grading.Notes, store.BlobVisibilityHidden); err != nil {
		return nil, err
	}
	if draft || fields.Grading.Mode == "analytic" {
		for _, item := range fields.Grading.Rubric {
			if err := refs.add(item.Notes, store.BlobVisibilityHidden); err != nil {
				return nil, err
			}
			if draft || item.LevelsEnabled {
				for _, level := range item.Levels {
					if err := refs.add(level.Criteria, store.BlobVisibilityHidden); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return refs, nil
}

func (s *ProblemService) syncDraftImages(ctx context.Context, tx pgx.Tx, prob store.Problem) error {
	refs, err := collectProblemImages(prob.StatementMD, prob.DraftConfigJSON, true)
	if err != nil {
		return err
	}
	now := s.clk.Now().UTC()
	digests := slices.Sorted(maps.Keys(refs))
	if digests == nil {
		digests = []string{}
	}
	err = s.problems.RetainDraftImagesTx(ctx, tx, prob.ID, digests, now, now.Add(blobstore.DefaultDraftDatasetTTL))
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: problem image is unavailable", ErrInvalidInput)
	}
	return err
}

func (s *ProblemService) AuthorizeImageUpload(ctx context.Context, actor *auth.Principal, id uuid.UUID) error {
	return s.authorizeProblemWrite(ctx, actor, id)
}

func (s *ProblemService) SaveDraftImage(ctx context.Context, actor *auth.Principal, id uuid.UUID, temp *blobstore.StagedTemp, mediaType string) error {
	return store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		prob, err := s.problems.GetProblemForUpdateTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if actor.User.GlobalRole != rbac.RoleAdmin {
			ok, err := s.problems.IsMaintainerTx(ctx, tx, id, actor.User.ID)
			if err != nil {
				return err
			}
			if !ok && prob.VisibilityScope == store.ProblemVisibilityScopeGroupPrivate && prob.OwnerGroupID != nil {
				ok, err = s.problems.IsMaintainerTx(ctx, tx, *prob.OwnerGroupID, actor.User.ID)
				if err != nil {
					return err
				}
			}
			if !ok {
				return ErrForbidden
			}
		}
		return s.blobSvc.CommitStagedBlobsWithOwnerTx(ctx, tx, []blobstore.StagedBlobSpec{{Temp: temp, MediaType: mediaType}}, store.BlobOwnerDraftImage, id.String(), store.BlobVisibilityHidden, false)
	})
}

func (s *ProblemService) CanReadDraftImage(ctx context.Context, actor *auth.Principal, id uuid.UUID, digest string) (bool, error) {
	if !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return false, nil
	}
	ok, err := s.isAdminOrMaintainer(ctx, actor, id)
	if !ok || err != nil {
		return false, err
	}
	return s.problems.HasDraftImage(ctx, id, digest, s.clk.Now().UTC())
}

func (s *ProblemService) createRevisionWithImages(ctx context.Context, tx pgx.Tx, rev store.ProblemRevision, manifest PluginManifest) error {
	if err := s.problems.CreateRevisionTx(ctx, tx, rev); err != nil {
		return err
	}
	refs, err := collectProblemImages(rev.StatementMD, rev.ProblemConfigJSON, false)
	if err != nil || len(refs) == 0 {
		return err
	}
	// Only the schema-projected solve view can make a referenced image public.
	projected, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, rev.ProblemConfigJSON)
	if err != nil {
		return err
	}
	visible, err := collectProblemImages(rev.StatementMD, projected, false)
	if err != nil {
		return err
	}
	for _, digest := range slices.Sorted(maps.Keys(refs)) {
		visibility := store.BlobVisibilityHidden
		if visible[digest] == store.BlobVisibilityPublic {
			visibility = store.BlobVisibilityPublic
		}
		if err := s.problems.PinRevisionImageTx(ctx, tx, rev, digest, visibility); err != nil {
			return err
		}
	}
	return nil
}

func (s *ProblemService) CanReadRevisionImage(ctx context.Context, actor *auth.Principal, id, revID uuid.UUID, member, digest string, authorView bool) (bool, error) {
	// Mock review requests the pinned source directly. Maintaining a group
	// never grants access to private grading images of its library members.
	view, err := s.GetRevision(ctx, actor, id, revID, !authorView || member != "")
	if err != nil {
		return false, err
	}
	if rev, ok := view.(RevisionAuthorView); ok {
		return s.problems.HasRevisionImage(ctx, rev.ID, digest, true)
	}
	return s.readViewImage(ctx, view, member, digest)
}

func (s *AssessmentService) CanReadItemImage(ctx context.Context, actor *auth.Principal, id, itemID uuid.UUID, member, digest string) (bool, error) {
	view, err := s.ItemRevision(ctx, actor, id, itemID, false)
	if err != nil {
		return false, err
	}
	return s.problems.readViewImage(ctx, view, member, digest)
}

func (s *ProblemService) readViewImage(ctx context.Context, view any, member, digest string) (bool, error) {
	review, staff := view.(itemReviewView)
	public := review.RevisionPublicView
	if !staff {
		public = view.(RevisionPublicView)
	}
	revID := public.ID
	if member != "" {
		i := slices.IndexFunc(public.GroupMembers, func(m GroupRevisionMemberPublicView) bool { return m.MemberID == member })
		if i < 0 {
			return false, nil
		}
		revID = public.GroupMembers[i].ChildProblemRevisionID
	}
	return s.problems.HasRevisionImage(ctx, revID, digest, staff)
}

func (s *SubmissionService) CanReadEvaluationImage(ctx context.Context, actor *auth.Principal, id uuid.UUID, digest string) (bool, error) {
	// Follow the same redacted feedback as the report, including archived and
	// child revisions. Knowing the digest of a private note is never enough.
	view, err := s.GetEvaluation(ctx, actor, id)
	if err != nil {
		return false, err
	}
	var feedback bool
	if view.Report != nil {
		refs := problemImages{}
		if err := refs.add(view.Report.ReferenceAnswerMD, store.BlobVisibilityHidden); err != nil {
			return false, err
		}
		_, feedback = refs[digest]
	}
	return s.problems.HasEvaluationImage(ctx, id, digest, feedback)
}
