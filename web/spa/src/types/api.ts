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
  | 'SelfCheck'
  | 'Graded';

export type ProblemKind = 'atomic' | 'group';
export type ProblemVisibilityScope = 'library' | 'group_private';

export interface GroupPluginCount {
  plugin_id: string;
  count: number;
}

export interface GroupSummaryView {
  member_count: number;
  total_points: number;
  plugin_breakdown: GroupPluginCount[];
}

export interface GroupMemberUpstreamDiff {
  pinned_title: string;
  latest_title: string;
  pinned_statement_md: string;
  latest_statement_md: string;
  config_changed: boolean;
}

export interface GroupDraftMemberView {
  member_id: string;
  ordinal: number;
  points: number;
  source_problem_id: string;
  source_slug?: string | null;
  source_title: string;
  source_statement_md?: string;
  source_draft_config?: Record<string, unknown>;
  source_public_config?: Record<string, unknown>;
  source_draft_version?: number;
  source_visibility: 'public' | 'private';
  source_visibility_scope: ProblemVisibilityScope;
  source_plugin_id: string;
  source_plugin_version: string;
  pinned_source_revision_id?: string | null;
  pinned_revision_no: number;
  pinned_revision_title?: string;
  latest_source_revision_id?: string | null;
  latest_revision_no?: number | null;
  latest_revision_title?: string;
  has_upstream_update: boolean;
  upstream_changes?: string[];
  upstream_diff?: GroupMemberUpstreamDiff | null;
  needs_inline_publish?: boolean;
}

export interface GroupRevisionMemberAuthorView {
  member_id: string;
  ordinal: number;
  points: number;
  child_problem_id: string;
  child_problem_revision_id: string;
  child_revision_no: number;
  title: string;
  plugin_id: string;
  plugin_version: string;
}

export interface GroupRevisionMemberPublicView {
  member_id: string;
  ordinal: number;
  points: number;
  child_problem_id: string;
  child_problem_revision_id: string;
  child_revision_no: number;
  title: string;
  statement_md: string;
  plugin_id: string;
  plugin_version: string;
  public_problem_config?: Record<string, unknown>;
  problem_config?: Record<string, unknown>;
  default_scoring?: Record<string, unknown>;
}

export interface ProblemRevisionPublic {
  id: string;
  problem_id: string;
  revision_no: number;
  title: string;
  statement_md: string;
  problem_kind?: ProblemKind;
  plugin_id: string;
  plugin_version: string;
  public_problem_config?: Record<string, unknown>;
  problem_config?: Record<string, unknown>;
  default_scoring?: Record<string, unknown>;
  group_members?: GroupRevisionMemberPublicView[];
  created_at: string;
}

export interface ProblemSummary {
  id: string;
  slug?: string | null;
  title: string;
  statement_md: string;
  visibility: 'public' | 'private';
  problem_kind?: ProblemKind;
  visibility_scope?: ProblemVisibilityScope;
  plugin_id: string;
  plugin_version: string;
  latest_revision_id?: string | null;
  latest_revision?: (ProblemRevisionPublic & Pick<ProblemRevisionAuthor, 'archived_at'>) | null;
  group_summary?: GroupSummaryView | null;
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
  problem_editor?: { widget?: string;[key: string]: unknown };
  report_viewer?: { widget?: string;[key: string]: unknown };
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
  member_id?: string;
  reference_id?: string;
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
  reference_answer_md?: string;
  review_comment?: string;
  self_check?: {
    statement_md: string;
    public_problem_config: Record<string, unknown>;
    reference_status: 'missing' | 'withheld' | 'visible';
  };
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
  file_download_restricted?: boolean;
  is_late: boolean;
  late_penalty_ratio: number;
  active_evaluation_id?: string | null;
  rejudge_in_progress: boolean;
  effective_status: EvaluationStatus;
  effective_verdict?: Verdict | string | null;
  effective_normalized_score?: number | null;
  effective_points?: number | null;
  scored_portion?: { earned: number; maximum: number; self_check: number };
  gradebook_points?: number;
  has_review_record: boolean;
  late_waived: boolean;
  created_at: string;
}

export interface MemberEvaluationView {
  manual_grading?: ManualGrading;
  member_id: string;
  ordinal: number;
  points: number;
  child_problem_id: string;
  child_problem_revision_id: string;
  title: string;
  plugin_id: string;
  plugin_version: string;
  evaluation_id: string;
  eval_seq?: number;
  status: EvaluationStatus;
  verdict?: Verdict | string | null;
  auto_normalized_score?: number | null;
  effective_normalized_score?: number | null;
  earned_points?: number | null;
  latest_review_id?: string | null;
  next_review_seq?: number;
  summary?: string;
  report?: GradeReport | null;
  live_progress?: LiveProgressSnapshot | null;
  diagnostic_summary?: Record<string, unknown> | null;
  started_at?: string | null;
  finished_at?: string | null;
  updated_at: string;
}

export interface EvaluationView {
  id: string;
  submission_id: string;
  active_evaluation_id?: string | null;
  rejudge_in_progress?: boolean;
  effective_points?: number | null;
  has_review_record?: boolean;
  parent_evaluation_id?: string | null;
  group_member_id?: string | null;
  eval_seq: number;
  trigger_kind: string;
  rejudge_batch_id?: string | null;
  status: EvaluationStatus;
  verdict?: Verdict | string | null;
  auto_normalized_score?: number | null;
  effective_normalized_score?: number | null;
  summary?: string;
  report?: GradeReport | null;
  member_evaluations?: MemberEvaluationView[] | null;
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

export type ObjectiveKind = 'single_choice' | 'multi_choice' | 'true_false' | 'fill_blank';
export type ObjectivePartialCreditMode = 'none' | 'proportional' | 'half_credit';

export interface ObjectiveOption {
  option_id: string;
  content_md: string;
}

export interface ObjectiveBlank {
  blank_id: string;
  label?: string;
  weight?: number;
  case_insensitive?: boolean;
  trim_whitespace?: boolean;
}

export interface ObjectivePublicConfig {
  kind?: ObjectiveKind;
  points?: number;
  options?: ObjectiveOption[];
  partial_credit_mode?: ObjectivePartialCreditMode;
  blanks?: ObjectiveBlank[];
}

export interface ObjectiveBlankGradeDetail {
  blank_id: string;
  label?: string;
  student_answer?: string;
  verdict: Verdict | string;
  score: number;
  max_score: number;
  accepted_answers?: string[];
}

export interface ObjectiveReportMeta {
  kind: ObjectiveKind;
  partial_credit_mode?: ObjectivePartialCreditMode;
  options?: ObjectiveOption[];
  blanks?: ObjectiveBlankGradeDetail[];
  student_answer?: {
    selected_option_id?: string;
    selected_option_ids?: string[];
    boolean_answer?: boolean;
    blank_answers?: Record<string, string>;
  };
  reference_answer?: string | string[] | boolean | Record<string, string[]>;
  explanation_md?: string;
  feedback_revealed?: boolean;
}

export interface ScoringLevel {
  id: string;
  label: string;
  score: number | null;
  criteria_md?: string;
}

export interface SubjectiveRubricItem {
  id: string;
  label: string;
  max_points: number | null;
  grading_notes_md?: string;
  levels_enabled?: boolean;
  levels?: ScoringLevel[];
}

export interface SubjectivePublicConfig {
  manual_grading?: { rubric?: Array<{ label: string; max_points?: number | null }> };
  answer_instructions_md?: string;
  answer_template_md?: string;
  allow_inline_images?: boolean;
  min_words?: number;
  max_words?: number;
  answer_mode: 'online' | 'file' | 'mixed';
  mixed_requirement?: 'either' | 'online' | 'file' | 'both';
  max_attachments?: number;
  max_attachment_mb?: number;
  max_total_mb?: number;
  allowed_extensions?: string[];
}

export interface ManualGrading {
  mode?: 'holistic' | 'analytic';
  max_points?: number | null;
  rubric?: SubjectiveRubricItem[];
  rubric_visibility?: 'hidden' | 'names' | 'points';
  reference_answer_md?: string;
  grading_notes_md?: string;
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

// --- Problem Authoring, Assessments, Reviews & Rejudge ---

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
  directories?: string[];
}

export interface ProblemRevisionAuthor {
  id: string;
  problem_id: string;
  revision_no: number;
  title: string;
  statement_md: string;
  problem_kind?: ProblemKind;
  plugin_id: string;
  plugin_version: string;
  problem_config: Record<string, unknown>;
  dataset_digest?: string | null;
  default_scoring?: Record<string, unknown>;
  group_members?: GroupRevisionMemberAuthorView[];
  archived_at?: string | null;
  published_by: string;
  created_at: string;
}

export interface ProblemAuthoringDetail extends ProblemSummary {
  draft_config?: Record<string, unknown>;
  draft_dataset_digest?: string | null;
  draft_version?: number;
  group_members?: GroupDraftMemberView[];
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
  draft_version: number;
  slug: string | null;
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
  default_template?: Record<string, unknown>;
}

export interface PluginListItem {
  id: string;
  plugin_id: string;
  version: string;
  major_version: number;
  plugin_api_version: string;
  execution_mode: string;
  enabled: boolean;
  supports_inline_group_authoring?: boolean;
  manifest: PluginManifestPayload;
  created_at: string;
  updated_at: string;
}

/* Admin Operations & Governance */

export interface PoolCapacityView {
  lightweight_slots: number;
  isolated_single_slots: number;
  isolated_single_memory_mb: number;
  heavy_parallel_cpu_cores: number;
  heavy_parallel_memory_mb: number;
}

export type PoolCreditsView = PoolCapacityView;

export interface NodePluginInfoView {
  plugin_id: string;
  version: string;
  plugin_api_version: string;
  execution_mode: string;
  circuit_state: string;
  last_error_code?: string;
}

export interface NodeTelemetryView {
  cpu_utilization: number;
  memory_utilization: number;
  free_disk_bytes: number;
  disk_watermark: string;
  disk_redline: boolean;
  sidecar_healthy: boolean;
  plugins: NodePluginInfoView[];
}

export interface JudgeNodeView {
  id: string;
  name: string;
  status: 'active' | 'draining' | 'revoked' | string;
  online: boolean;
  draining: boolean;
  capabilities: string[];
  plugins: NodePluginInfoView[];
  total_capacity: PoolCapacityView;
  available_credits: PoolCreditsView;
  active_lease_count: number;
  heartbeat_count: number;
  last_heartbeat_at?: string | null;
  last_seen_at?: string | null;
  revoked_at?: string | null;
  telemetry?: NodeTelemetryView | null;
  red_flags: string[];
  created_at: string;
}

export interface QueueClassStatus {
  depth: number;
  oldest_wait_seconds: number;
}

export interface BlobGCStatus {
  last_run_at?: string | null;
  last_outcome: string;
  consecutive_failures: number;
}

export interface OpsRedFlags {
  disk_redline_nodes: string[];
  sidecar_unhealthy_nodes: string[];
  open_circuit_plugins: string[];
  offline_active_nodes: string[];
  unmatchable_work_units: number;
  blob_gc_failing: boolean;
  panel_storage_low_space: boolean;
}

export interface OpsStatusSummary {
  online_nodes: number;
  draining_nodes: number;
  revoked_nodes: number;
  offline_nodes: number;
  total_capacity: PoolCapacityView;
  available_credits: PoolCreditsView;
  queues: Record<string, QueueClassStatus>;
  blob_gc: BlobGCStatus;
  storage_free_bytes: number;
  storage_free_percent: number;
  red_flags: OpsRedFlags;
}

export interface ListNodesResponse {
  nodes: JudgeNodeView[];
}

export interface NodeMutationResponse {
  node: JudgeNodeView;
}

export interface EnrollmentTokenResponse {
  token_id: string;
  enrollment_token: string;
  note: string;
  expires_at: string;
}

export interface AdminPluginManifest {
  plugin_id?: string;
  version?: string;
  plugin_api_version?: string;
  execution_mode?: string;
  display_name?: string;
  description?: string;
  ui_slots?: UISlotsConfig;
  [key: string]: unknown;
}

export interface AdminPluginView {
  id: string;
  plugin_id: string;
  version: string;
  major_version: number;
  plugin_api_version: string;
  execution_mode: string;
  enabled: boolean;
  manifest: AdminPluginManifest;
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
  shuffle_items?: boolean;
  shuffle_options?: boolean;
  created_by: string;
  created_at: string;
  my_roles?: AssessmentRole[];
}

export interface AssessmentItem {
  member_count?: number;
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
  effective_points: number | null;
  effective_verdict?: Verdict | string | null;
  submission_count: number;
  updated_at: string;
}

export interface ListAssessmentsResponse {
  assessments: AssessmentSummary[];
  next_cursor?: string | null;
}

export interface AssessmentDetailResponse {
  review_workload?: { count: number; points: number; reviewers: number };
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
  member_id?: string | null;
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
  member_id?: string;
  expected_review_seq?: number;
  kind: ReviewKind;
  normalized_score?: number;
  score?: number;
  score_item_scores?: ReviewScoreItem[];
  comment: string;
  internal_note: string;
  waive_late_penalty: boolean;
}

export interface RejudgeRequest {
  force_override_reviewed?: boolean;
  reason?: string;
  member_id?: string;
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

export interface ListPluginsResponse {
  plugins: AdminPluginView[];
}

export interface PluginMutationResponse {
  plugin: AdminPluginView;
}

export interface UploadPluginPackageResponse {
  plugin: AdminPluginView;
  asset_count: number;
  total_asset_bytes: number;
}

export interface UninstallPluginResponse {
  status: string;
  plugin_id: string;
  version: string;
}

export interface AdminSettingsResponse {
  self_registration_enabled: boolean;
}

export interface ListUsersResponse {
  users: User[];
}

export interface UpdateUserResponse {
  user: User;
}

export interface BatchImportUsersResponse {
  imported_count: number;
  users: User[];
}

export interface AuditLogEntry {
  id: string;
  actor_user_id?: string | null;
  actor_type: string;
  action: string;
  target_type: string;
  target_id: string;
  metadata: Record<string, unknown>;
  ip_address?: string | null;
  created_at: string;
}

export interface ListAuditLogsResponse {
  audit_logs: AuditLogEntry[];
}

export interface DiagnosticAttempt {
  attempt_no: number;
  node_id?: string;
  lease_id?: string;
  error_category?: string;
  message?: string;
  recorded_at: string;
}

export interface DiagnosticSummary {
  evaluation_id?: string;
  error_category?: string;
  message?: string;
  details?: unknown;
  node_id?: string;
  lease_id?: string;
  attempt_no?: number;
  overflow?: boolean;
  stderr_tail?: string;
  attempts?: DiagnosticAttempt[];
  [key: string]: unknown;
}

export interface DiagnosticOverflowArtifactRef {
  name: string;
  sha256: string;
  size_bytes: number;
  kind: string;
  purpose: string;
  media_type: string;
  download_url: string;
  expires_at?: string | null;
}

export interface AdminWorkUnitTimelineItem {
  work_unit_id: string;
  stage_id: string;
  unit_id: string;
  kind: string;
  execution_class: string;
  status: string;
  node_id?: string | null;
  lease_id?: string | null;
  attempt_no: number;
  max_attempts: number;
  unit_outcome?: string | null;
  created_at: string;
  dispatched_at?: string | null;
  finished_at?: string | null;
  diagnostic_summary?: DiagnosticSummary | null;
  diagnostic_overflow_artifact?: DiagnosticOverflowArtifactRef | null;
}

export interface AdminEvaluationWorkUnitsView {
  evaluation_id: string;
  submission_id: string;
  work_units: AdminWorkUnitTimelineItem[];
}
