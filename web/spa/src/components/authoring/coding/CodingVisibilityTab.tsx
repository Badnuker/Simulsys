import { useLocale } from '../../../contexts/LocaleContext';
import type { ValidationDiagnostic } from '../../../types/api';
import type { CodingSemanticIssue } from '../../../utils/codingAuthoring';
import type { SchemaValidationError } from '../../../utils/jsonSchemaValidator';
import { StudentVisibilityPanel } from '../StudentVisibilityPanel';

export interface CodingVisibilityTabProps {
  pluginKey: string;
  configJsonText: string;
  jsonError: string | null;
  schemaErrors: readonly SchemaValidationError[];
  semanticIssues: readonly CodingSemanticIssue[];
  serverDiagnostics: readonly ValidationDiagnostic[];
  studentPreview: {
    projected: Record<string, unknown>;
    strippedPaths: string[];
  };
  onConfigJsonTextChange: (raw: string) => void;
}

interface DiagnosticEntry {
  key: string;
  severity: 'error' | 'warning';
  path?: string;
  code?: string;
  message: string;
}

export function CodingVisibilityTab({
  pluginKey,
  configJsonText,
  jsonError,
  schemaErrors,
  semanticIssues,
  serverDiagnostics,
  studentPreview,
  onConfigJsonTextChange,
}: CodingVisibilityTabProps) {
  const { locale, t } = useLocale();

  const entries: DiagnosticEntry[] = [];
  if (jsonError) {
    entries.push({
      key: 'json-error',
      severity: 'error',
      path: '$',
      code: 'JSON_SYNTAX',
      message: jsonError,
    });
  }
  schemaErrors.forEach((err, i) => {
    entries.push({
      key: `schema-${err.path}-${i}`,
      severity: 'error',
      path: err.field || err.path,
      code: 'SCHEMA',
      message: err.message,
    });
  });
  semanticIssues.forEach((issue, i) => {
    entries.push({
      key: `semantic-${issue.path}-${issue.code}-${i}`,
      severity: issue.severity,
      path: issue.path,
      code: issue.code,
      message: locale === 'zh-CN' ? issue.messageZh : issue.messageEn,
    });
  });
  serverDiagnostics.forEach((d, i) => {
    entries.push({
      key: `server-${d.path ?? ''}-${d.code ?? ''}-${i}`,
      severity: d.severity === 'warning' ? 'warning' : 'error',
      path: d.path,
      code: d.code,
      message: d.message,
    });
  });

  const hasErrors = entries.some((e) => e.severity === 'error');

  return (
    <div className="va-grid-2" style={{ alignItems: 'start' }}>
      <StudentVisibilityPanel studentPreview={studentPreview} />

      <section className="card">
        <div className="card-head">
          <strong>{t('authoring.coding.configJsonTitle')}</strong>
          <span className="badge mono">{pluginKey}</span>
        </div>
        <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div data-testid="coding-live-diagnostics">
            <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '6px' }}>
              {t('authoring.coding.diagnosticsPanelTitle')}
            </div>
            {entries.length === 0 ? (
              <div className="alert alert-ok" data-testid="coding-diagnostics-all-clear">
                {t('authoring.coding.diagnosticsAllClear')}
              </div>
            ) : (
              <div className={`alert ${hasErrors ? 'alert-err' : 'alert-warn'}`}>
                <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '13px' }}>
                  {entries.map((entry) => (
                    <li key={entry.key}>
                      {entry.path && <code className="mono">{entry.path}</code>}{' '}
                      {entry.code && <span className="badge mono">{entry.code}</span>}{' '}
                      {entry.message}
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>

          <textarea
            className="input mono"
            data-testid="problem-config-json-editor"
            rows={18}
            value={configJsonText}
            onChange={(e) => onConfigJsonTextChange(e.target.value)}
          />
        </div>
      </section>
    </div>
  );
}
