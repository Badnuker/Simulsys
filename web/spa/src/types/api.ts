export type GlobalRole = 'admin' | 'instructor' | 'student';

export type PATScope =
  | 'problems:read'
  | 'problems:write'
  | 'assessments:read'
  | 'assessments:write'
  | 'submissions:read'
  | 'submissions:write'
  | 'reviews:write'
  | 'admin';

export const ALL_PAT_SCOPES: readonly PATScope[] = [
  'problems:read',
  'problems:write',
  'assessments:read',
  'assessments:write',
  'submissions:read',
  'submissions:write',
  'reviews:write',
  'admin',
] as const;

export interface User {
  id: string;
  username: string;
  email: string;
  display_name: string;
  global_role: GlobalRole;
  is_active: boolean;
}

export interface AuthConfigResponse {
  self_registration_enabled: boolean;
}

export interface LoginResponse {
  user: User;
  csrf_token: string;
  expires_at: string;
}

export interface MeResponse {
  user: User;
  principal_type: string;
  csrf_token?: string;
  scopes?: string[];
}

export interface RegisterResponse {
  user: User;
}

export interface APIToken {
  id: string;
  name: string;
  token_prefix: string;
  scopes: PATScope[];
  expires_at: string;
  last_used_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface CreateAPITokenRequest {
  name: string;
  scopes: PATScope[];
  expires_in_seconds?: number;
  expires_at?: string;
}

export interface CreateAPITokenResponse {
  token: string;
  api_token: APIToken;
}

export interface ListAPITokensResponse {
  api_tokens: APIToken[];
}

export interface ErrorEnvelope {
  error?: {
    code?: string;
    message?: string;
    details?: unknown;
  };
  request_id?: string;
}

export type EvaluationStatus =
  | 'Pending'
  | 'Running'
  | 'AwaitingReview'
  | 'Completed'
  | 'Failed'
  | 'Canceled';

export type Verdict =
  | 'Accepted'
  | 'Partial'
  | 'WrongAnswer'
  | 'CompileError'
  | 'TimeLimitExceeded'
  | 'MemoryLimitExceeded'
  | 'OutputLimitExceeded'
  | 'RuntimeError'
  | 'SystemError'
  | 'Skipped'
  | 'Graded';

export interface ProblemRevisionPublic {
  id: string;
  problem_id: string;
  revision_no: number;
  title: string;
  statement_md: string;
  plugin_id: string;
  plugin_version: string;
  public_problem_config?: Record<string, unknown>;
  problem_config?: Record<string, unknown>;
  default_scoring?: Record<string, unknown>;
  created_at: string;
}

export interface ProblemSummary {
  id: string;
  slug?: string | null;
  title: string;
  statement_md: string;
  visibility: 'public' | 'private';
  plugin_id: string;
  plugin_version: string;
  latest_revision_id?: string | null;
  latest_revision?: ProblemRevisionPublic | null;
  is_maintainer?: boolean;
  created_at: string;
  updated_at: string;
}

export interface ListProblemsResponse {
  problems: ProblemSummary[];
}

export interface GetProblemResponse {
  problem: ProblemSummary;
}

export interface UIAnswerInputSchema {
  widget?: 'form' | 'code_editor' | 'markdown_editor' | string;
  workspace_layout?: 'split' | 'inline_sheet';
  layout?: string;
  language_field?: string;
  code_field?: string;
  allowed_languages_from?: string;
  attachments_widget?: string;
  [key: string]: unknown;
}

export interface UISchema {
  answer_input?: UIAnswerInputSchema;
  problem_editor?: { widget?: string; [key: string]: unknown };
  report_viewer?: { widget?: string; [key: string]: unknown };
  [key: string]: unknown;
}

export interface UISlotSpec {
  entry: string;
  mode?: 'augment' | 'replace';
  needs_wasm?: boolean;
}

export interface UISlotsConfig {
  problem_editor?: UISlotSpec;
  answer_input?: UISlotSpec;
  report_viewer?: UISlotSpec;
}

export interface PluginUIDescriptor {
  plugin_id: string;
  requested_version: string;
  resolved_version: string;
  display_name: string;
  execution_mode: string;
  answer_payload_schema: Record<string, unknown>;
  ui_schema?: UISchema;
  ui_slots?: UISlotsConfig;
  assets_base_url?: string;
}

export interface AnswerAttachment {
  artifact_id?: string;
  name: string;
  sha256: string;
  size_bytes: number;
  kind?: string;
  media_type?: string;
  label?: string;
}

export interface AnswerPayload {
  schema_version: string;
  content: Record<string, unknown>;
  attachments?: AnswerAttachment[];
}

export interface UploadAttachmentResponse {
  sha256: string;
  size_bytes: number;
  media_type: string;
  deduplicated?: boolean;
  reference_id?: string;
}

export interface LiveUnitProgress {
  unit_id: string;
  completed_cases: number;
  total_cases: number;
  log_tail?: string;
  log_truncated?: boolean;
  updated_at: string;
}

export interface LiveStageProgress {
  stage_id: string;
  completed_cases: number;
  total_cases: number;
  units?: LiveUnitProgress[];
}

export interface LiveProgressSnapshot {
  completed_cases: number;
  total_cases: number;
  stages?: LiveStageProgress[];
  updated_at: string;
}

export interface CaseRunReport {
  case_id: string;
  verdict: Verdict | string;
  visibility?: string;
  dispatch_attempt?: number;
  note?: string;
  metrics?: Record<string, unknown>;
}

export interface StageReport {
  stage_id: string;
  kind?: string;
  verdict?: string;
  max_attempt_no?: number;
  case_runs?: CaseRunReport[];
}

export interface ScoreItemReport {
  id: string;
  label?: string;
  score: number | null;
  max_score: number;
  verdict?: Verdict | string | null;
  comment?: string;
  visibility?: string;
}

export interface ArtifactRefReport {
  artifact_id?: string;
  name: string;
  sha256: string;
  size_bytes: number;
  kind?: string;
  purpose?: string;
  visibility?: string;
  media_type?: string;
  label?: string;
}

export interface GradeReport {
  verdict: Verdict | string | null;
  normalized_score: number | null;
  raw_score?: number | null;
  raw_max_score?: number | null;
  summary?: string;
  stages?: StageReport[];
  score_items?: ScoreItemReport[];
  metrics?: Record<string, unknown>;
  artifacts?: ArtifactRefReport[];
  score_overridden_by?: string | null;
}

export interface SubmissionView {
  id: string;
  user_id: string;
  problem_id: string;
  problem_revision_id: string;
  assessment_id?: string | null;
  assessment_item_id?: string | null;
  assessment_attempt_id?: string | null;
  answer_payload?: AnswerPayload;
  is_late: boolean;
  late_penalty_ratio: number;
  active_evaluation_id?: string | null;
  rejudge_in_progress: boolean;
  effective_status: EvaluationStatus;
  effective_verdict?: Verdict | string | null;
  effective_normalized_score?: number | null;
  effective_points?: number | null;
  has_review_record: boolean;
  late_waived: boolean;
  created_at: string;
}

export interface EvaluationView {
  id: string;
  submission_id: string;
  eval_seq: number;
  trigger_kind: string;
  rejudge_batch_id?: string | null;
  status: EvaluationStatus;
  verdict?: Verdict | string | null;
  auto_normalized_score?: number | null;
  effective_normalized_score?: number | null;
  summary?: string;
  report?: GradeReport | null;
  live_progress?: LiveProgressSnapshot | null;
  diagnostic_summary?: Record<string, unknown> | null;
  started_at?: string | null;
  finished_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface CreateSubmissionResponse {
  submission: SubmissionView;
  evaluation: EvaluationView;
}

export interface ListSubmissionsResponse {
  submissions: SubmissionView[];
  next_cursor?: string | null;
}

export interface GetSubmissionResponse {
  submission: SubmissionView;
}

export interface ListSubmissionEvaluationsResponse {
  evaluations: EvaluationView[];
}

export interface GetEvaluationResponse {
  evaluation: EvaluationView;
}

export interface ObjectiveItemConfig {
  item_id: string;
  kind: 'single_choice' | 'multi_choice' | 'fill_blank';
  prompt: string;
  options?: string[];
  points: number;
  partial_credit?: boolean;
  case_insensitive?: boolean;
}

export interface ObjectivePublicConfig {
  items?: ObjectiveItemConfig[];
}

export interface ShortAnswerRubricItem {
  id: string;
  label: string;
  max_points: number;
}

export interface ShortAnswerPublicConfig {
  min_words?: number;
  max_words?: number;
  allow_attachments?: boolean;
  max_attachments?: number;
  rubric?: ShortAnswerRubricItem[];
}

export interface OICodingPublicConfig {
  judge_mode?: 'standard' | 'interactive';
  allowed_languages?: string[];
  time_limit_ms?: number;
  memory_limit_mb?: number;
  output_limit_kb?: number;
  io_mode?: 'stdio' | 'file';
  input_filename?: string;
  output_filename?: string;
  forbid_pragma_optimize?: boolean;
  subtasks?: Array<{
    id: string;
    label?: string;
    points: number;
    scoring_mode?: string;
    depends_on?: string[];
    fail_fast?: boolean;
  }>;
}

// --- Slice 4 Ticket 05: Problem Authoring, Assessments, Reviews & Rejudge ---

export interface DatasetSummaryFile {
  path: string;
  size_bytes: number;
  mode: string;
  sha256: string;
}

export interface DatasetSummaryView {
  dataset_digest: string;
  file_count: number;
  total_bytes: number;
  files: DatasetSummaryFile[];
}

export interface ProblemRevisionAuthor {
  id: string;
  problem_id: string;
  revision_no: number;
  title: string;
  statement_md: string;
  plugin_id: string;
  plugin_version: string;
  problem_config: Record<string, unknown>;
  dataset_digest?: string | null;
  default_scoring?: Record<string, unknown>;
  archived_at?: string | null;
  published_by: string;
  created_at: string;
}

export interface ProblemAuthoringDetail extends ProblemSummary {
  draft_config?: Record<string, unknown>;
  draft_dataset_digest?: string | null;
  draft_version?: number;
  created_by?: string;
}

export interface ProblemMaintainer {
  problem_id: string;
  user_id: string;
  granted_by?: string | null;
  created_at: string;
}

export interface ValidationDiagnostic {
  path?: string;
  code?: string;
  message: string;
  severity?: string;
}

export interface PublishRevisionResponse {
  revision: ProblemRevisionAuthor;
  validation_request_id: string;
  derived_summary?: Record<string, unknown>;
}

export interface PluginManifestPayload {
  plugin_id?: string;
  version?: string;
  display_name?: string;
  description?: string;
  execution_mode?: string;
  problem_config_schema?: Record<string, unknown>;
  answer_payload_schema?: Record<string, unknown>;
  ui_schema?: UISchema;
  ui_slots?: UISlotsConfig;
  default_scoring?: Record<string, unknown>;
}

export interface PluginListItem {
  id: string;
  plugin_id: string;
  version: string;
  major_version: number;
  plugin_api_version: string;
  execution_mode: string;
  enabled: boolean;
  manifest: PluginManifestPayload;
  created_at: string;
  updated_at: string;
}

export type AssessmentAccessMode = 'public' | 'invite_code' | 'roster_only';
export type LatePolicy = 'reject' | 'accept_no_penalty' | 'accept_with_penalty';
export type ScoringAggregation = 'best_score' | 'latest_submission';
export type VisibilityPolicy = 'none' | 'score_and_verdict_only' | 'case_summary' | 'full_feedback';
export type AssessmentRole = 'manager' | 'grader' | 'participant';

export interface AssessmentSummary {
  id: string;
  title: string;
  description_md: string;
  access_mode: AssessmentAccessMode;
  starts_at: string;
  ends_at: string;
  closed_at?: string | null;
  duration_seconds?: number | null;
  late_policy: LatePolicy;
  late_deadline?: string | null;
  late_penalty_config?: Record<string, unknown>;
  max_submissions?: number | null;
  cooldown_seconds: number;
  scoring_aggregation: ScoringAggregation;
  during_assessment: VisibilityPolicy;
  after_assessment: VisibilityPolicy;
  created_by: string;
  created_at: string;
  my_roles?: AssessmentRole[];
}

export interface AssessmentItem {
  id: string;
  assessment_id: string;
  problem_id: string;
  problem_revision_id: string;
  ordinal: number;
  max_points: number;
  policy_overrides?: Record<string, unknown>;
  created_at: string;
}

export interface AssessmentMember {
  user_id: string;
  role: AssessmentRole;
}

export interface AssessmentAttempt {
  id: string;
  assessment_id: string;
  user_id: string;
  started_at: string;
  effective_deadline: string;
}

export interface AssessmentItemScore {
  assessment_id: string;
  user_id: string;
  assessment_item_id: string;
  best_or_latest_submission_id?: string | null;
  effective_normalized_score?: number | null;
  effective_points: number;
  effective_verdict?: Verdict | string | null;
  submission_count: number;
  updated_at: string;
}

export interface ListAssessmentsResponse {
  assessments: AssessmentSummary[];
  next_cursor?: string | null;
}

export interface AssessmentDetailResponse {
  assessment: AssessmentSummary;
  items: AssessmentItem[];
  my_roles?: AssessmentRole[];
  my_attempt?: AssessmentAttempt | null;
}

export interface AssessmentItemRevisionResponse {
  revision: ProblemRevisionPublic & {
    problem_config?: Record<string, unknown>;
  };
}

export type ReviewKind = 'initial_review' | 'score_override';

export interface ReviewScoreItem {
  score_item_id: string;
  score: number;
  max_score: number;
  comment?: string;
}

export interface ReviewRecord {
  id: string;
  evaluation_id: string;
  review_seq: number;
  kind: ReviewKind;
  reviewer_id: string;
  normalized_score: number;
  score_item_scores?: ReviewScoreItem[] | null;
  comment: string;
  internal_note?: string;
  waive_late_penalty: boolean;
  self_review: boolean;
  created_at: string;
}

export interface CreateReviewRequest {
  kind: ReviewKind;
  normalized_score: number;
  score_item_scores?: ReviewScoreItem[];
  comment: string;
  internal_note: string;
  waive_late_penalty: boolean;
}

export interface RejudgeRequest {
  force_override_reviewed?: boolean;
  reason?: string;
}

export interface RejudgeBatchRequest extends RejudgeRequest {
  assessment_id?: string;
  problem_id?: string;
}

export interface RejudgeBatchView {
  id: string;
  assessment_id?: string | null;
  problem_id?: string | null;
  force_override_reviewed: boolean;
  reason?: string | null;
  enqueued_count: number;
  skipped_count: number;
  status: EvaluationStatus | string;
  created_at: string;
  finished_at?: string | null;
}
