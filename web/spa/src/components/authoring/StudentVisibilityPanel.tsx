import type { ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';

export interface StudentVisibilityPanelProps {
  studentPreview: {
    projected: Record<string, unknown>;
    strippedPaths: string[];
  };
  sectionClassName?: string;
  bodyClassName?: string;
  maxJsonHeight?: string;
  children?: ReactNode;
}

export function StudentVisibilityPanel({
  studentPreview,
  sectionClassName = 'card',
  bodyClassName = 'card-pad',
  maxJsonHeight = '340px',
  children,
}: StudentVisibilityPanelProps) {
  const { t } = useLocale();

  return (
    <section className={sectionClassName}>
      <div className="card-head">
        <strong>{t('authoring.previewColTitle')}</strong>
        <span className="badge badge-accent mono">x-student-visible</span>
      </div>
      <div className={bodyClassName} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div>
          <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '6px' }}>
            {t('authoring.previewStrippedTitle')}
          </div>
          {studentPreview.strippedPaths.length > 0 ? (
            <div
              data-testid="stripped-fields-list"
              style={{ display: 'flex', flexWrap: 'wrap', gap: '6px' }}
            >
              {studentPreview.strippedPaths.map((p) => (
                <span key={p} className="badge badge-warn mono">
                  {p}
                </span>
              ))}
            </div>
          ) : (
            <div style={{ fontSize: '13px', color: 'var(--text-soft)' }}>
              {t('authoring.previewStrippedEmpty')}
            </div>
          )}
        </div>

        <div>
          <div style={{ fontSize: '12.5px', fontWeight: 700, marginBottom: '6px' }}>
            {t('authoring.previewVisibleTitle')}
          </div>
          <pre
            data-testid="student-visible-preview-json"
            className="diff-log-box"
            style={{ padding: '10px', margin: 0, maxHeight: maxJsonHeight }}
          >
            {JSON.stringify(studentPreview.projected, null, 2)}
          </pre>
        </div>

        {children}
      </div>
    </section>
  );
}
