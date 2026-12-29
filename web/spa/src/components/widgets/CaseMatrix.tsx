import { useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { CaseRunReport, StageReport } from '../../types/api';
import { verdictBadgeClass } from '../../utils/format';
import { DiffLogViewerWidget } from './DiffLogViewerWidget';

export function CaseMatrix({ stages, notesOnly }: { stages: StageReport[]; notesOnly: boolean }) {
  // The coding viewer already provides its case matrix; retain only the
  // additional per-case notes not covered by the interactive timeline.
  if (notesOnly) return stages.map(stage => stage.case_runs?.map(run => run.note && (
    <CaseNote key={stage.stage_id + ':' + run.case_id} stage={stage.stage_id} run={run} />
  )));
  return stages.map((stage) => stage.case_runs?.length
    ? <StageCases key={stage.stage_id} stage={stage} cases={stage.case_runs} /> : null);
}

function CaseNote({ stage, run }: { stage: string; run: CaseRunReport }) {
  const { t } = useLocale();
  const [open, setOpen] = useState(false);
  return <div>
    <button type="button" className="btn btn-sm" aria-expanded={open} onClick={() => setOpen(!open)}>
      {stage} · {run.case_id} · {t(open ? 'report.hideDetail' : 'report.toggleDetail')}
    </button>
    {open && run.note && <DiffLogViewerWidget content={run.note} mode="auto" title={run.case_id} maxHeight={240} />}
  </div>;
}

function StageCases({ stage, cases }: { stage: StageReport; cases: CaseRunReport[] }) {
  const { t } = useLocale();
  const [open, setOpen] = useState(false);
  return (
    <section className="card" data-testid="report-stages">
      <button type="button" className="card-head" aria-expanded={open}
        style={{ width: '100%', cursor: 'pointer', flexWrap: 'wrap', color: 'var(--text)' }}
        onClick={() => setOpen(!open)}>
        <strong>{t('report.stagesTitle')} · {stage.stage_id} {stage.kind}</strong>
        {stage.verdict && <span className={verdictBadgeClass(stage.verdict)}>
          {t(`verdicts.${stage.verdict}` as TranslationKey)}
        </span>}
        <span className="badge mono">{cases.length} · {open ? t('report.hideDetail') : t('report.toggleDetail')}</span>
      </button>
      {open && <div style={{ overflowX: 'auto' }}>
        <table className="tbl" aria-label={stage.stage_id}>
          <thead>
            <tr>
              <th>{t('report.colCaseId')}</th>
              <th>{t('report.colCaseVerdict')}</th>
              <th>{t('report.colCaseMetrics')}</th>
              <th>{t('report.colCaseAttempt')}</th>
              <th>{t('report.colCaseNote')}</th>
            </tr>
          </thead>
          <tbody>
            {cases.map((caseRun) => <CaseRunRow key={caseRun.case_id} caseRun={caseRun} />)}
          </tbody>
        </table>
      </div>}
    </section>
  );
}

function formatMetrics(metrics?: Record<string, unknown>): string {
  if (!metrics) return '-';
  const parts: string[] = [];
  if (typeof metrics.time_ms === 'number') parts.push(`${metrics.time_ms} ms`);
  if (typeof metrics.memory_kb === 'number') parts.push(`${metrics.memory_kb} KB`);
  if (typeof metrics.exit_code === 'number') parts.push(`exit ${metrics.exit_code}`);
  if (typeof metrics.exit_order === 'string') parts.push(metrics.exit_order);
  for (const [k, v] of Object.entries(metrics)) {
    if (k === 'time_ms' || k === 'memory_kb' || k === 'exit_code' || k === 'exit_order') {
      continue;
    }
    if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') {
      parts.push(`${k}=${String(v)}`);
    }
  }
  return parts.length > 0 ? parts.join(' · ') : '-';
}

function CaseRunRow({ caseRun }: { caseRun: CaseRunReport }) {
  const { t } = useLocale();
  const [isOpen, setOpen] = useState(false);
  const hasNote = Boolean(caseRun.note && caseRun.note.trim());

  return (
    <>
      <tr>
        <td className="mono">{caseRun.case_id}</td>
        <td>
          <span className={verdictBadgeClass(caseRun.verdict)}>
            {t(`verdicts.${caseRun.verdict}` as TranslationKey)}
          </span>
        </td>
        <td className="mono" style={{ fontSize: '12.5px' }}>
          {formatMetrics(caseRun.metrics)}
        </td>
        <td className="mono">{caseRun.dispatch_attempt ? `#${caseRun.dispatch_attempt}` : '-'}</td>
        <td>
          {hasNote ? (
            <button type="button" className="btn btn-xs" aria-expanded={isOpen} onClick={() => setOpen(!isOpen)}>
              {isOpen ? t('report.hideDetail') : t('report.toggleDetail')}
            </button>
          ) : (
            '-'
          )}
        </td>
      </tr>
      {hasNote && isOpen && (
        <tr>
          <td colSpan={5} style={{ background: 'var(--surface-subtle)' }}>
            <DiffLogViewerWidget
              content={caseRun.note || ''}
              title={caseRun.case_id}
              mode="auto"
              maxHeight={240}
            />
          </td>
        </tr>
      )}
    </>
  );
}
