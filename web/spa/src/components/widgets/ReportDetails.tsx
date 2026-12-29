import { useMemo, useState, type ReactNode } from 'react';
import { submissionsApi } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { EvaluationView, MemberEvaluationView, PluginUIDescriptor } from '../../types/api';
import { isCodingPlugin } from '../../utils/codingAuthoring';
import { formatBytes, verdictBadgeClass } from '../../utils/format';
import { PluginSlotFrame } from '../plugin/PluginSlotFrame';
import { CaseMatrix } from './CaseMatrix';
import { DiffLogViewerWidget } from './DiffLogViewerWidget';
import { extractObjectiveReportMeta, ObjectiveGradeCard } from './ObjectiveGradeCard';
import { ReviewFeedback } from './ReviewFeedback';

interface Props {
  evaluation: EvaluationView | MemberEvaluationView;
  submissionId: string;
  parentId?: string;
  descriptor?: PluginUIDescriptor | null;
  slotMode: 'readonly' | 'review';
  customReportSlot?: ReactNode;
  customReportSlotMode?: 'augment' | 'replace';
}

/** One renderer per run, including group members. Keep authorized downloads
 * available even if a plugin replaces the standard body or fails to load. */
export function ReportDetails({ evaluation, submissionId, parentId, descriptor, slotMode,
  customReportSlot, customReportSlotMode }: Props) {
  const { t } = useLocale();
  const [loaded, setLoaded] = useState(false);
  const [fallback, setFallback] = useState(false);
  const memberId = 'member_id' in evaluation ? evaluation.member_id : undefined;
  const evaluationId = 'evaluation_id' in evaluation ? evaluation.evaluation_id : evaluation.id;
  const report = evaluation.report;
  const verdict = evaluation.verdict ?? report?.verdict ?? null;
  const score = evaluation.effective_normalized_score ?? report?.normalized_score ?? null;
  const payload = useMemo(() => ({
    evaluation_id: evaluationId, submission_id: submissionId, parent_evaluation_id: parentId,
    member_id: memberId, status: evaluation.status, verdict, normalized_score: score, report,
  }), [evaluationId, submissionId, parentId, memberId, evaluation.status, verdict, score, report]);
  if (!report) return null;
  const objective = extractObjectiveReportMeta(report.metrics);
  const coding = isCodingPlugin(descriptor?.plugin_id);
  const slot = descriptor?.ui_slots?.report_viewer;
  const hasCodingData = !coding || report.stages?.some(stage => stage.case_runs?.length) || !!report.artifacts?.length;
  const available = descriptor && slot && hasCodingData;
  const mounted = available && (!memberId || loaded);
  const replaced = customReportSlot ? customReportSlotMode === 'replace' : mounted && slot.mode === 'replace' && !fallback;
  const pluginCases = coding && mounted && !fallback && !customReportSlot;

  return <>
    {customReportSlot ?? (mounted ? (
      <PluginSlotFrame
        slot="report_viewer"
        pluginId={descriptor.plugin_id}
        resolvedVersion={descriptor.resolved_version}
        slotSpec={slot}
        assetsBaseUrl={descriptor.assets_base_url}
        mode={slotMode}
        reportMode={slot.mode ?? 'augment'}
        payload={payload}
        submissionId={submissionId}
        artifacts={report.artifacts ?? []}
        onFallbackChange={setFallback}
      />
    ) : available && (
      <button type="button" className="btn btn-sm" data-testid={`load-member-report-slot-${memberId}`}
        onClick={() => setLoaded(true)}>{t('groupReport.loadCustomReport')}</button>
    ))}
    {!replaced && (objective ? <ObjectiveGradeCard meta={objective} verdict={verdict} /> : <>
      {report.stages && <CaseMatrix stages={report.stages} notesOnly={!!pluginCases} />}
      {!!report.score_items?.length && <section className="card" data-testid="report-score-items">
        <div className="card-head"><strong>{t('report.scoreItemsTitle')}</strong></div>
        <div style={{ overflowX: 'auto' }}>
          <table className="tbl" aria-label={t('report.scoreItemsTitle')}>
            <thead><tr>
              <th>{t('report.colItemLabel')}</th>
              <th>{t('report.colItemScore')}</th>
              <th>{t('report.colItemVerdict')}</th>
              <th>{t('report.colItemComment')}</th>
            </tr></thead>
            <tbody>{report.score_items.map(item => <tr key={item.id}>
              <th scope="row" title={item.id}>{item.label || item.id}</th>
              <td className="mono">{item.score ?? '—'} / {item.max_score}</td>
              <td>{item.verdict ? <span className={verdictBadgeClass(item.verdict)}>
                {t(`verdicts.${item.verdict}` as TranslationKey)}
              </span> : '—'}</td>
              <td style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{item.comment || '—'}</td>
            </tr>)}</tbody>
          </table>
        </div>
      </section>}
    </>)}
    {!report.self_check && (report.review_comment || report.reference_answer_md) && (
      <div className="card card-pad" style={{ display: 'grid', gap: '12px', overflowWrap: 'anywhere' }}>
        <ReviewFeedback report={report} evaluationId={evaluationId} />
      </div>
    )}
    {report?.artifacts && report.artifacts.length > 0 && (
      <section className="card" data-testid="report-artifacts">
        <div className="card-head">
          <strong>{t('report.artifactsTitle')}</strong>
          <span className="badge mono">{report.artifacts.length}</span>
        </div>
        <div style={{ overflowX: 'auto' }}>
          <table className="tbl">
            <thead>
              <tr>
                <th>{t('report.colArtifactName')}</th>
                <th>{t('report.colArtifactType')}</th>
                <th>{t('report.colArtifactSize')}</th>
                <th>{t('report.colArtifactVisibility')}</th>
                <th>{t('problems.colAction')}</th>
              </tr>
            </thead>
            <tbody>
              {report.artifacts.map((art, idx) => (
                <tr key={`${art.sha256}-${idx}`}>
                  <td>
                    <div className="mono" style={{ fontWeight: 600 }}>
                      {art.name}
                    </div>
                    {art.label && (
                      <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                        {art.label}
                      </div>
                    )}
                  </td>
                  <td className="mono">{art.media_type || 'application/octet-stream'}</td>
                  <td className="mono">{formatBytes(art.size_bytes)}</td>
                  <td>
                    <span className="badge mono">{art.visibility || 'public'}</span>
                  </td>
                  <td>
                    <a
                      className="btn btn-xs btn-primary"
                      href={submissionsApi.getArtifactDownloadUrl(
                        submissionId,
                        art.sha256,
                        memberId,
                      )}
                      download={art.name}
                    >
                      {t('report.downloadArtifact')}
                    </a>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    )}
  </>;
}

export function ReportDiagnostics({ evaluation }: Pick<Props, 'evaluation'>) {
  const { t } = useLocale();
  if (evaluation.status !== 'Failed' || !evaluation.diagnostic_summary) return null;
  return <details className="card card-pad" data-testid="report-diagnostic-summary">
    <summary>{t('report.diagnosticTitle')}</summary>
    <DiffLogViewerWidget content={JSON.stringify(evaluation.diagnostic_summary, null, 2)} mode="log"
      title={t('report.diagnosticTitle')} maxHeight={220} />
  </details>;
}
